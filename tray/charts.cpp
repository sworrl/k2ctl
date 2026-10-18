#include "charts.h"

#include <QDateTime>
#include <QMouseEvent>
#include <QPainter>
#include <QPainterPath>
#include <QToolTip>
#include <QtMath>

#include "theme.h"

namespace Charts {

static void drawNoData(QPainter &p, const QWidget *w, const QString &why) {
    const Viz::Theme t = Viz::Theme::current();
    p.setPen(t.dim);
    QFont f = w->font();
    f.setPixelSize(11);
    p.setFont(f);
    p.drawText(w->rect().adjusted(4, 2, -4, -2), Qt::AlignCenter | Qt::TextWordWrap, why.isEmpty() ? QString("no data yet") : why);
}

// ---- TimeChart ----------------------------------------------------------------------------------

TimeChart::TimeChart(QWidget *parent, bool compact) : QWidget(parent), m_compact(compact) {
    setMouseTracking(true);
    setMinimumHeight(compact ? 32 : 140);
    setSizePolicy(QSizePolicy::Expanding, compact ? QSizePolicy::Fixed : QSizePolicy::Expanding);
}

void TimeChart::setSeries(const QVector<Series> &s, std::function<QString(double)> fmt, const QString &noData) {
    m_series = s;
    m_fmt = fmt;
    m_noData = noData;
    if (!m_fixed) {
        bool first = true;
        for (const Series &x : s)
            for (const Point &p : x.points) {
                if (first) {
                    m_min = m_max = p.v;
                    first = false;
                }
                m_min = qMin(m_min, p.v);
                m_max = qMax(m_max, p.v);
            }
        const double span = m_max - m_min;
        m_min -= span * 0.15;
        m_max += span * 0.15;
        if (m_max - m_min < 1) {
            m_min -= 0.5;
            m_max += 0.5;
        }
    }
    update();
}

QRectF TimeChart::plotRect() const {
    if (m_compact) return QRectF(rect()).adjusted(1, 3, -1, -3);
    return QRectF(rect()).adjusted(52, 10, -10, -24);
}

void TimeChart::paintEvent(QPaintEvent *) {
    const Viz::Theme t = Viz::Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    int n = 0;
    double t0 = 0, t1 = 0;
    for (const Series &s : m_series)
        for (const Point &pt : s.points) {
            if (!n++) t0 = t1 = pt.t;
            t0 = qMin(t0, pt.t);
            t1 = qMax(t1, pt.t);
        }
    if (n < 2) {
        if (!m_compact) drawNoData(p, this, m_noData.isEmpty() ? "fewer than two samples so far" : m_noData);
        else {
            p.setPen(QPen(t.grid, 1));
            p.drawLine(QPointF(2, height() / 2.0), QPointF(width() - 2, height() / 2.0));
        }
        return;
    }
    if (t1 <= t0) t1 = t0 + 1;
    const QRectF r = plotRect();
    auto X = [&](double tt) { return r.left() + (tt - t0) / (t1 - t0) * r.width(); };
    auto Y = [&](double v) { return r.bottom() - (v - m_min) / (m_max - m_min) * r.height(); };
    if (!m_compact) {
        const QFont af = Viz::monoFont(10);
        p.setFont(af);
        for (int i = 0; i <= 4; ++i) {
            const double v = m_min + (m_max - m_min) * i / 4;
            p.setPen(QPen(i == 0 ? t.axis : t.grid, 1));
            p.drawLine(QPointF(r.left(), Y(v)), QPointF(r.right(), Y(v)));
            p.setPen(t.dim);
            p.drawText(QRectF(0, Y(v) - 8, r.left() - 6, 16), Qt::AlignRight | Qt::AlignVCenter, m_fmt ? m_fmt(v) : QString::number(v));
        }
        p.setPen(t.dim);
        const bool days = t1 - t0 > 36 * 3600;
        for (int i = 0; i <= 4; ++i) {
            const double tt = t0 + (t1 - t0) * i / 4;
            const QString lab = QDateTime::fromSecsSinceEpoch(qint64(tt)).toString(days ? "MM-dd HH:mm" : "HH:mm");
            p.drawText(QRectF(X(tt) - 40, r.bottom() + 4, 80, 18), Qt::AlignCenter, lab);
        }
    }
    int si = 0;
    for (const Series &s : m_series) {
        const QColor c = s.color.isValid() ? s.color : t.accent;
        const bool target = s.name.endsWith("target");
        QPainterPath path;
        bool started = false;
        double prevT = -1;
        for (const Point &pt : s.points) {
            // a gap longer than 2 minutes is drawn as a gap, not a line through missing data
            if (!started || pt.t - prevT > 120) {
                path.moveTo(X(pt.t), Y(pt.v));
                started = true;
            } else {
                path.lineTo(X(pt.t), Y(pt.v));
            }
            prevT = pt.t;
        }
        if (!target && (m_series.size() == 1 || m_compact || si == 0)) {
            QPainterPath area = path;
            if (!s.points.isEmpty()) {
                area.lineTo(X(s.points.last().t), r.bottom());
                area.lineTo(X(s.points.first().t), r.bottom());
                area.closeSubpath();
            }
            QLinearGradient g(0, r.top(), 0, r.bottom());
            QColor a1 = c, a2 = c;
            a1.setAlphaF(t.dark ? 0.26 : 0.18);
            a2.setAlphaF(0.02);
            g.setColorAt(0, a1);
            g.setColorAt(1, a2);
            p.fillPath(area, g);
        }
        QPen pen(c, m_compact ? 1.5 : 2, target ? Qt::DashLine : Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin);
        if (target) pen.setColor(QColor(c.red(), c.green(), c.blue(), 140));
        p.setPen(pen);
        p.setBrush(Qt::NoBrush);
        p.drawPath(path);
        if (!target && !s.points.isEmpty()) {
            const QPointF end(X(s.points.last().t), Y(s.points.last().v));
            p.setPen(QPen(t.surface, 1.5));
            p.setBrush(c);
            p.drawEllipse(end, m_compact ? 2.4 : 3.5, m_compact ? 2.4 : 3.5);
        }
        ++si;
    }
    if (m_hoverT >= t0 && m_hoverT <= t1 && !m_compact) {
        p.setPen(QPen(t.axis, 1, Qt::DashLine));
        p.drawLine(QPointF(X(m_hoverT), r.top()), QPointF(X(m_hoverT), r.bottom()));
    }
    if (!m_compact && m_series.size() > 1) {
        int x = int(r.left()) + 6;
        p.setFont(Viz::monoFont(10.5));
        for (const Series &s : m_series) {
            if (s.name.endsWith("target")) continue;
            const QColor c = s.color.isValid() ? s.color : t.accent;
            p.setPen(Qt::NoPen);
            p.setBrush(c);
            p.drawRoundedRect(QRectF(x, r.top() + 3, 10, 10), 2, 2);
            p.setPen(t.ink2);
            p.drawText(QPointF(x + 14, r.top() + 12), s.name);
            x += 24 + QFontMetrics(p.font()).horizontalAdvance(s.name);
        }
    }
}

void TimeChart::mouseMoveEvent(QMouseEvent *e) {
    const QRectF r = plotRect();
    double t0 = 1e18, t1 = -1;
    for (const Series &s : m_series)
        for (const Point &pt : s.points) {
            t0 = qMin(t0, pt.t);
            t1 = qMax(t1, pt.t);
        }
    if (t1 <= t0) return;
    const double tt = t0 + (e->position().x() - r.left()) / r.width() * (t1 - t0);
    m_hoverT = tt;
    QStringList lines{QDateTime::fromSecsSinceEpoch(qint64(tt)).toString("HH:mm:ss")};
    for (const Series &s : m_series) {
        const Point *best = nullptr;
        for (const Point &pt : s.points)
            if (!best || qAbs(pt.t - tt) < qAbs(best->t - tt)) best = &pt;
        if (best && qAbs(best->t - tt) < 120) lines << QString("%1: %2").arg(s.name, m_fmt ? m_fmt(best->v) : QString::number(best->v));
    }
    QToolTip::showText(e->globalPosition().toPoint(), lines.join('\n'), this);
    update();
}

void TimeChart::leaveEvent(QEvent *) {
    m_hoverT = -1;
    update();
}

// ---- Gauge ----------------------------------------------------------------------------------------

Gauge::Gauge(QWidget *parent, int size) : QWidget(parent), m_size(size) { setFixedSize(size, size); }

void Gauge::setValue(double v, const QString &text, const QColor &color, double tick, const QString &noData) {
    m_v = v;
    m_text = text;
    m_color = color;
    m_tick = tick;
    m_noData = noData;
    setAccessibleName(text);
    update();
}

void Gauge::paintEvent(QPaintEvent *) {
    const Viz::Theme t = Viz::Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    if (m_v < 0) {
        drawNoData(p, this, m_noData);
        return;
    }
    const int d = qMin(width(), height()) - 10;
    const QRectF r((width() - d) / 2.0, (height() - d) / 2.0, d, d);
    p.setPen(QPen(t.grid, d * 0.1, Qt::SolidLine, Qt::RoundCap));
    p.drawArc(r, 225 * 16, -270 * 16);
    const QColor c = m_color.isValid() ? m_color : t.accent;
    p.setPen(QPen(c, d * 0.1, Qt::SolidLine, Qt::RoundCap));
    p.drawArc(r, 225 * 16, int(-270 * 16 * qBound(0.0, m_v, 1.0)));
    if (m_tick >= 0) {
        const double a = qDegreesToRadians(225.0 - 270.0 * qBound(0.0, m_tick, 1.0));
        const QPointF c0 = r.center();
        const double r0 = d / 2.0 - d * 0.12, r1 = d / 2.0 + d * 0.02;
        p.setPen(QPen(t.ink, 1.5));
        p.drawLine(QPointF(c0.x() + r0 * std::cos(a), c0.y() - r0 * std::sin(a)), QPointF(c0.x() + r1 * std::cos(a), c0.y() - r1 * std::sin(a)));
    }
    p.setPen(t.ink);
    p.setFont(Viz::monoFont(d * 0.2, true));
    p.drawText(r, Qt::AlignCenter, m_text);
}

} // namespace Charts
