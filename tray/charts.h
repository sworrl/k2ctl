#pragma once
#include <QColor>
#include <QString>
#include <QVector>
#include <QWidget>
#include <functional>

// Small native charts (QPainter) in the theme's colours. Every chart takes a "no data" reason;
// with no data it says so instead of drawing zeros. Hovering shows exact values.
namespace Charts {

struct Point {
    double t; // unix seconds
    double v;
};

struct Series {
    QString name;
    QVector<Point> points;
    QColor color;
};

// Time series, one or more lines. compact = sparkline (no axes). A dashed series draws the
// target under the actual (temperatures).
class TimeChart : public QWidget {
    Q_OBJECT
public:
    explicit TimeChart(QWidget *parent = nullptr, bool compact = false);
    void setSeries(const QVector<Series> &s, std::function<QString(double)> fmt, const QString &noData = QString());
    void setRange(double minV, double maxV) {
        m_min = minV;
        m_max = maxV;
        m_fixed = true;
        update();
    }
    QSize sizeHint() const override { return m_compact ? QSize(160, 40) : QSize(520, 200); }

protected:
    void paintEvent(QPaintEvent *) override;
    void mouseMoveEvent(QMouseEvent *e) override;
    void leaveEvent(QEvent *) override;

private:
    QRectF plotRect() const;
    QVector<Series> m_series;
    std::function<QString(double)> m_fmt;
    QString m_noData;
    bool m_compact;
    double m_min = 0, m_max = 1;
    bool m_fixed = false;
    double m_hoverT = -1;
};

// A ring gauge, 0..1, with a label in the middle; a tick marks a target.
class Gauge : public QWidget {
    Q_OBJECT
public:
    explicit Gauge(QWidget *parent = nullptr, int size = 88);
    void setValue(double v, const QString &text, const QColor &color, double tick = -1, const QString &noData = QString());
    QSize sizeHint() const override { return QSize(m_size, m_size); }

protected:
    void paintEvent(QPaintEvent *) override;

private:
    int m_size;
    double m_v = -1, m_tick = -1;
    QColor m_color;
    QString m_text, m_noData;
};

} // namespace Charts
