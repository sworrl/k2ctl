#include "sensorgraphic.h"

#include <QLinearGradient>
#include <QPainter>
#include <QPainterPath>
#include <QtMath>
#include <algorithm>

#include "theme.h"

using namespace SensorGraphic;

void SensorGraphicDelegate::pushSample(const QString &key, double v, int keep) {
    auto &h = m_hist[key];
    h.push_back(v);
    while (h.size() > keep) h.pop_front();
}

const QVector<double> &SensorGraphicDelegate::history(const QString &key) const {
    auto it = m_hist.find(key);
    return it == m_hist.end() ? m_empty : it.value();
}

QSize SensorGraphicDelegate::sizeHint(const QStyleOptionViewItem &opt, const QModelIndex &idx) const {
    QSize s = QStyledItemDelegate::sizeHint(opt, idx);
    s.setHeight(qMax(s.height(), 24));
    if (idx.column() == 2) s.setWidth(170);
    return s;
}

// Heat colour: chamber blue -> ok green -> warn amber -> nozzle red as ratio goes 0..1.
static QColor heat(double r, const Viz::Theme &t) {
    r = qBound(0.0, r, 1.0);
    auto mix = [](const QColor &a, const QColor &b, double k) {
        return QColor::fromRgbF(a.redF() + (b.redF() - a.redF()) * k, a.greenF() + (b.greenF() - a.greenF()) * k, a.blueF() + (b.blueF() - a.blueF()) * k);
    };
    if (r < 0.33) return mix(t.chamber, t.ok, r / 0.33);
    if (r < 0.66) return mix(t.ok, t.warn, (r - 0.33) / 0.33);
    return mix(t.warn, t.nozzle, (r - 0.66) / 0.34);
}

static void drawSpark(QPainter *p, const QRectF &r, const QVector<double> &h, const QColor &c, const Viz::Theme &t, double lo = 0, double hi = 0) {
    if (h.size() < 2) {
        p->setPen(QPen(t.grid, 1));
        p->drawLine(QPointF(r.left(), r.center().y()), QPointF(r.right(), r.center().y()));
        return;
    }
    double mn = lo, mx = hi;
    if (mn == mx) {
        mn = *std::min_element(h.begin(), h.end());
        mx = *std::max_element(h.begin(), h.end());
        if (qFuzzyCompare(mn, mx)) {
            mn -= 1;
            mx += 1;
        }
        const double pad = (mx - mn) * 0.1;
        mn -= pad;
        mx += pad;
    }
    QPainterPath path;
    const double dx = r.width() / double(qMax(1, h.size() - 1));
    for (int i = 0; i < h.size(); ++i) {
        const double y = r.bottom() - (h[i] - mn) / (mx - mn) * r.height();
        if (i == 0) path.moveTo(r.left(), y);
        else path.lineTo(r.left() + i * dx, y);
    }
    QPainterPath fill = path;
    fill.lineTo(r.right(), r.bottom());
    fill.lineTo(r.left(), r.bottom());
    QColor fc = c;
    fc.setAlpha(45);
    p->fillPath(fill, fc);
    p->setPen(QPen(c, 1.3));
    p->drawPath(path);
    p->setBrush(c);
    p->setPen(Qt::NoPen);
    p->drawEllipse(path.currentPosition(), 1.8, 1.8);
}

static void drawBar(QPainter *p, const QRectF &r, double ratio, const QColor &c, const Viz::Theme &t, double tick = -1) {
    p->setPen(Qt::NoPen);
    p->setBrush(t.grid);
    p->drawRoundedRect(r, 3, 3);
    QRectF f = r;
    f.setWidth(r.width() * qBound(0.0, ratio, 1.0));
    if (f.width() > 0.5) {
        p->setBrush(c);
        p->drawRoundedRect(f, 3, 3);
    }
    if (tick >= 0) {
        const double x = r.left() + r.width() * qBound(0.0, tick, 1.0);
        p->setPen(QPen(t.ink, 1.5));
        p->drawLine(QPointF(x, r.top() - 2), QPointF(x, r.bottom() + 2));
    }
}

static void drawFan(QPainter *p, const QRectF &r, double pct, const Viz::Theme &t) {
    const QPointF c = r.center();
    const double R = r.height() / 2.0;
    const QColor col = pct > 0 ? t.info : t.dim;
    p->setPen(Qt::NoPen);
    p->setBrush(col);
    for (int i = 0; i < 3; ++i) {
        p->save();
        p->translate(c);
        p->rotate(i * 120.0);
        QPainterPath b;
        b.moveTo(0, 0);
        b.cubicTo(R * 0.9, -R * 0.2, R * 0.9, -R * 0.9, R * 0.15, -R * 0.75);
        b.closeSubpath();
        p->drawPath(b);
        p->restore();
    }
    p->drawEllipse(c, R * 0.22, R * 0.22);
    p->setBrush(Qt::NoBrush);
    p->setPen(QPen(t.grid, 2));
    QRectF a(c.x() - R - 1, c.y() - R - 1, 2 * R + 2, 2 * R + 2);
    p->drawArc(a, 0, 360 * 16);
    if (pct > 0) {
        p->setPen(QPen(col, 2));
        p->drawArc(a, 90 * 16, int(-360 * 16 * qBound(0.0, pct / 100.0, 1.0)));
    }
}

static void drawLed(QPainter *p, const QRectF &r, bool on, const Viz::Theme &t) {
    const QPointF c(r.left() + 8, r.center().y());
    p->setPen(Qt::NoPen);
    if (on) {
        QColor glow = t.ok;
        glow.setAlpha(70);
        p->setBrush(glow);
        p->drawEllipse(c, 7, 7);
    }
    p->setBrush(on ? t.ok : t.grid);
    p->drawEllipse(c, 4.5, 4.5);
    p->setPen(QPen(on ? t.ok.lighter(140) : t.dim, 1));
    p->setBrush(Qt::NoBrush);
    p->drawEllipse(c, 4.5, 4.5);
}

static void drawSwatch(QPainter *p, const QRectF &r, const QStringList &colors, const Viz::Theme &t) {
    QRectF s(r.left(), r.top() + 2, 44, r.height() - 4);
    p->setPen(QPen(t.border2, 1));
    if (colors.size() > 1) {
        QLinearGradient g(s.topLeft(), s.topRight());
        for (int i = 0; i < colors.size(); ++i) g.setColorAt(double(i) / (colors.size() - 1), QColor(colors[i]));
        p->setBrush(g);
    } else {
        p->setBrush(colors.isEmpty() ? QColor(t.dim) : QColor(colors[0]));
    }
    p->drawRoundedRect(s, 4, 4);
}

static void drawAxis(QPainter *p, const QRectF &r, const QVariantList &v, const Viz::Theme &t) {
    const QColor cols[3] = {t.nozzle, t.ok, t.chamber};
    static const char *lbl[3] = {"X", "Y", "Z"};
    const double h = (r.height() - 2) / 3.0;
    p->setFont(Viz::monoFont(7, true));
    for (int i = 0; i < 3 && i < v.size(); ++i) {
        QRectF row(r.left() + 10, r.top() + 1 + i * h, r.width() - 10, h - 1.5);
        p->setPen(cols[i]);
        p->drawText(QRectF(r.left(), row.top() - 1, 9, h + 2), Qt::AlignVCenter | Qt::AlignLeft, lbl[i]);
        static const double axisMax[3] = {262.0, 262.0, 270.0}; // Creality K2 travel
        drawBar(p, row, v[i].toDouble() / axisMax[i], cols[i], t);
    }
}

static void drawTag(QPainter *p, const QRectF &r, const Viz::Theme &t) {
    QPainterPath tag;
    const double y = r.center().y();
    tag.moveTo(r.left() + 1, y - 5);
    tag.lineTo(r.left() + 11, y - 5);
    tag.lineTo(r.left() + 16, y);
    tag.lineTo(r.left() + 11, y + 5);
    tag.lineTo(r.left() + 1, y + 5);
    tag.closeSubpath();
    p->setPen(QPen(t.dim, 1));
    p->setBrush(t.panel3);
    p->drawPath(tag);
    p->setBrush(t.dim);
    p->setPen(Qt::NoPen);
    p->drawEllipse(QPointF(r.left() + 5, y), 1.3, 1.3);
}

void SensorGraphicDelegate::paint(QPainter *p, const QStyleOptionViewItem &opt, const QModelIndex &idx) const {
    if (idx.column() != 2) {
        QStyledItemDelegate::paint(p, opt, idx);
        return;
    }
    QStyleOptionViewItem o = opt;
    o.text.clear();
    QStyledItemDelegate::paint(p, o, idx);

    const int kind = idx.data(KindRole).toInt();
    if (kind == None) return;
    const Viz::Theme t = Viz::Theme::current();
    QRectF r = QRectF(opt.rect).adjusted(6, 3, -6, -3);
    p->save();
    p->setRenderHint(QPainter::Antialiasing, true);
    const double v = idx.data(ValueRole).toDouble();
    const double mx = idx.data(MaxRole).toDouble();
    const QString key = idx.data(KeyRole).toString();

    switch (kind) {
    case Temp: {
        const double target = idx.data(TargetRole).toDouble();
        const double scale = mx > 0 ? mx : 300;
        QRectF bar(r.left(), r.center().y() - 4, 62, 8);
        drawBar(p, bar, v / scale, heat(v / scale, t), t, target > 0 ? target / scale : -1);
        drawSpark(p, QRectF(r.left() + 70, r.top(), r.width() - 70, r.height()), history(key), heat(v / scale, t), t);
        break;
    }
    case Percent: {
        const bool fan = idx.data(AuxRole).toDouble() != 0;
        double x = r.left();
        if (fan) {
            drawFan(p, QRectF(r.left(), r.top(), r.height(), r.height()), v, t);
            x += r.height() + 8;
        }
        QRectF bar(x, r.center().y() - 4, r.right() - x - 2, 8);
        drawBar(p, bar, v / 100.0, v > 0 ? t.accent : t.dim, t);
        break;
    }
    case Factor: {
        QRectF bar(r.left(), r.center().y() - 4, r.width() - 4, 8);
        drawBar(p, bar, v / 200.0, qAbs(v - 100) < 0.5 ? t.ok : t.warn, t, 0.5);
        break;
    }
    case Bool:
        drawLed(p, r, v != 0, t);
        break;
    case Swatch:
        drawSwatch(p, r, idx.data(ColorsRole).toStringList(), t);
        break;
    case Spark:
        drawSpark(p, r, history(key), t.accent, t);
        break;
    case Axis:
        drawAxis(p, r, idx.data(VectorRole).toList(), t);
        break;
    case Box: {
        const double hum = idx.data(AuxRole).toDouble();
        const double tmax = idx.data(Aux2Role).toDouble() > 0 ? idx.data(Aux2Role).toDouble() : 60;
        QRectF tb(r.left(), r.top() + 1, r.width() - 4, 6), hb(r.left(), r.bottom() - 7, r.width() - 4, 6);
        drawBar(p, tb, v / tmax, heat(v / tmax, t), t);
        drawBar(p, hb, hum / 100.0, hum > 50 ? t.warn : t.chamber, t);
        break;
    }
    case Text:
    default:
        drawTag(p, r, t);
        break;
    }
    p->restore();
}
