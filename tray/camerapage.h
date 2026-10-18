#pragma once
#include <QDateTime>
#include <QImage>
#include <QPointer>
#include <QTimer>
#include <QVector>

#include "macnative.h"
#include "page.h"

class QLabel;
class QNetworkReply;
class QPushButton;
class QSpinBox;
class QStackedWidget;
class TrayApp;

// A picture that keeps its aspect inside the widget, on the deep ground with rounded corners,
// with a line of words when there is none yet. Used by the camera, the timelapse and the
// overview's camera card.
class StillView : public QWidget {
    Q_OBJECT
public:
    explicit StillView(QWidget *parent = nullptr, double aspect = 16.0 / 9.0);
    void setImage(const QImage &img);
    void setMessage(const QString &m);
    const QImage &image() const { return m_img; }
    QSize sizeHint() const override { return QSize(640, int(640 / m_aspect)); }
    bool hasHeightForWidth() const override { return true; }
    int heightForWidth(int w) const override { return int(w / m_aspect); }
    // a caption drawn bottom left over the picture (frame index, time)
    void setCaption(const QString &c);

protected:
    void paintEvent(QPaintEvent *) override;

private:
    QImage m_img;
    QString m_msg, m_caption;
    double m_aspect;
};

// Live H.264 stream (/api/camera/stream.h264 or :8000/stream.h264, hardware-decoded on macOS at
// 15 fps with zero printer CPU), falling back to stills from k2cam (/api/camera/snapshot.jpg?w=),
// the printer AI's /api/camera/capture.jpg (older k2ctl), or an MJPEG stream URL from Settings.
class CameraFeed : public QObject {
    Q_OBJECT
public:
    explicit CameraFeed(TrayApp *app, QObject *parent = nullptr);
    ~CameraFeed() override;
    void setInterval(int ms);
    void setWidth(int w) { m_w = w; }
    void start();
    void stop();
    bool running() const { return m_timer.isActive(); }
    void fetchOnce();
    QString source() const { return m_source; }
    QDateTime lastFrame() const { return m_last; }
    double fps() const { return m_fps; }

signals:
    void frame(const QImage &img);
    void failed(const QString &why);

private:
    void tryFetch();
    void startH264Stream(const QUrl &u, int nextModeOn404);
    void recordFrame(const QImage &img);
    TrayApp *m_app;
    QTimer m_timer;
    int m_w = 960;
    int m_intervalMs = 1000;
    int m_mode = -2; // -2 k2ctl stream.h264, -1 direct :8000/stream.h264, 0 snapshot, 1 capture, 2 mjpeg, 3 none
    bool m_busy = false;
    QString m_source;
    QDateTime m_last;
    QVector<qint64> m_frameTimes;
    double m_fps = 0.0;
    QPointer<QNetworkReply> m_mjpeg;
    QPointer<QNetworkReply> m_stream;
    QByteArray m_buf;
    class MacNative::H264Decoder *m_h264 = nullptr;
};

// The Camera page: the still, refreshed every second by default, with a pause, the interval,
// "save still" and the live view (the dashboard's WebRTC page: embedded with Qt WebEngine when
// the build has it, else in the browser).
class CameraPage : public Page {
    Q_OBJECT
public:
    explicit CameraPage(TrayApp *app, QWidget *parent = nullptr);
    void setActive(bool on) override;
    void refresh() override;

private:
    void updateHud();
    CameraFeed *m_feed;
    StillView *m_view;
    QLabel *m_hud, *m_note;
    QPushButton *m_pause, *m_save, *m_live;
    QSpinBox *m_interval;
    QTimer m_age;
    QStackedWidget *m_stack = nullptr;
#ifdef K2CTL_WEBENGINE
    class QWebEngineView *m_web = nullptr;
#endif
};
