#pragma once
#include <QFrame>
#include <QJsonObject>
#include <QTimer>
#include <QVector>

#include "charts.h"
#include "page.h"

class QLabel;
class QPushButton;
class CameraFeed;
class StillView;
namespace Viz {
class ProgressRing;
class MicroHeader;
}

// One temperature as a tile: the reading big, the target under it, a sparkline of the last
// half hour. Click opens Sensors.
class TempTile : public QFrame {
    Q_OBJECT
public:
    explicit TempTile(const QString &key, const QString &name, QWidget *parent = nullptr);
    void setReading(double actual, double target, double maxC, bool known);
    void setHistory(const QVector<Charts::Point> &actual, const QVector<Charts::Point> &target);
    QString key() const { return m_key; }
signals:
    void clicked();

protected:
    void mouseReleaseEvent(QMouseEvent *e) override;

private:
    QString m_key;
    QLabel *m_value, *m_target;
    Charts::TimeChart *m_spark;
};

// The first page: the job card (ring, layer, time left, state pill, quick actions), the
// temperatures with sparklines, the CFS box, the camera still every ten seconds, the printer.
class OverviewPage : public Page {
    Q_OBJECT
public:
    explicit OverviewPage(TrayApp *app, QWidget *parent = nullptr);
    void setActive(bool on) override;
    void refresh() override;

signals:
    void navigate(const QString &section);

protected:
    bool eventFilter(QObject *o, QEvent *e) override;

private:
    void applyStatus();
    void fetchHistory();
    Viz::ProgressRing *m_ring;
    QLabel *m_title, *m_pill, *m_headline, *m_detail, *m_fans;
    QPushButton *m_pause, *m_cancel, *m_light, *m_recFans;
    QVector<TempTile *> m_tiles;
    QLabel *m_cfsValue, *m_cfsSub;
    Viz::MicroHeader *m_cfsHead;
    QLabel *m_printerValue, *m_printerSub;
    StillView *m_still;
    CameraFeed *m_feed;
    QLabel *m_camInfo;
    QTimer m_history;
    QJsonObject m_hist;
};
