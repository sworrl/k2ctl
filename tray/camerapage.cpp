#include "camerapage.h"

#include <QDesktopServices>
#include <QFileDialog>
#include <QHBoxLayout>
#include <QLabel>
#include <QNetworkReply>
#include <QPainter>
#include <QPainterPath>
#include <QPushButton>
#include <QSpinBox>
#include <QStackedWidget>
#include <QStandardPaths>
#include <QVBoxLayout>
#ifdef K2CTL_WEBENGINE
#include <QWebEngineSettings>
#include <QWebEngineView>
#endif

#include "symbols.h"
#include "theme.h"
#include "toast.h"
#include "tray.h"
#include "util.h"

// ---- StillView ---------------------------------------------------------------------------------

StillView::StillView(QWidget *parent, double aspect) : QWidget(parent), m_aspect(aspect) {
    setSizePolicy(QSizePolicy::Expanding, QSizePolicy::Expanding);
    setMinimumSize(160, 90);
}

void StillView::setImage(const QImage &img) {
    m_img = img;
    if (!img.isNull()) m_aspect = double(img.width()) / qMax(1, img.height());
    update();
}
void StillView::setMessage(const QString &m) {
    m_msg = m;
    update();
}
void StillView::setCaption(const QString &c) {
    m_caption = c;
    update();
}

void StillView::paintEvent(QPaintEvent *) {
    const Viz::Theme t = Viz::Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    p.setRenderHint(QPainter::SmoothPixmapTransform);
    QPainterPath clip;
    clip.addRoundedRect(QRectF(rect()).adjusted(0.5, 0.5, -0.5, -0.5), 9, 9);
    p.fillPath(clip, t.deep);
    p.setClipPath(clip);
    if (!m_img.isNull()) {
        QSize s = m_img.size().scaled(size(), Qt::KeepAspectRatio);
        const QRect r(QPoint((width() - s.width()) / 2, (height() - s.height()) / 2), s);
        p.drawImage(r, m_img);
    } else {
        p.setPen(t.dim);
        QFont f = font();
        f.setPixelSize(12);
        p.setFont(f);
        p.drawText(rect().adjusted(16, 8, -16, -8), Qt::AlignCenter | Qt::TextWordWrap, m_msg.isEmpty() ? QString("No picture yet") : m_msg);
    }
    if (!m_caption.isEmpty()) {
        QFont cf = Viz::monoFont(11, true);
        p.setFont(cf);
        const QFontMetricsF fm(cf);
        const QRectF cr(10, height() - 10 - fm.height() - 6, fm.horizontalAdvance(m_caption) + 14, fm.height() + 6);
        p.setPen(Qt::NoPen);
        p.setBrush(QColor(0, 0, 0, 150));
        p.drawRoundedRect(cr, 5, 5);
        p.setPen(QColor("#e6edf5"));
        p.drawText(cr, Qt::AlignCenter, m_caption);
    }
    p.setClipping(false);
    p.setPen(QPen(t.border, 1));
    p.setBrush(Qt::NoBrush);
    p.drawPath(clip);
}

// ---- CameraFeed --------------------------------------------------------------------------------

CameraFeed::CameraFeed(TrayApp *app, QObject *parent) : QObject(parent), m_app(app) {
    if (MacNative::H264Decoder::supported()) {
        m_h264 = new MacNative::H264Decoder([this](const QImage &img) { recordFrame(img); });
        m_mode = -2;
    } else {
        m_mode = 0;
    }
    m_timer.setInterval(1000);
    connect(&m_timer, &QTimer::timeout, this, &CameraFeed::tryFetch);
}

CameraFeed::~CameraFeed() {
    stop();
    delete m_h264;
}

void CameraFeed::recordFrame(const QImage &img) {
    const qint64 now = QDateTime::currentMSecsSinceEpoch();
    m_last = QDateTime::fromMSecsSinceEpoch(now);
    m_frameTimes.append(now);
    while (m_frameTimes.size() > 16 || (!m_frameTimes.isEmpty() && now - m_frameTimes.first() > 3000)) {
        m_frameTimes.removeFirst();
    }
    if (m_frameTimes.size() >= 2 && m_frameTimes.last() > m_frameTimes.first()) {
        m_fps = double(m_frameTimes.size() - 1) * 1000.0 / double(m_frameTimes.last() - m_frameTimes.first());
    } else {
        m_fps = 0.0;
    }
    emit frame(img);
}

void CameraFeed::setInterval(int ms) {
    m_intervalMs = qMax(250, ms);
    m_timer.setInterval(m_intervalMs);
    if (m_h264 && m_intervalMs > 1000 && m_stream) {
        m_stream->abort();
    } else if (m_h264 && m_intervalMs <= 1000 && m_mode >= 0) {
        m_mode = -2;
        if (m_timer.isActive()) tryFetch();
    }
}

void CameraFeed::start() {
    if (!m_timer.isActive()) {
        if (m_h264 && m_intervalMs <= 1000 && m_mode >= 0) m_mode = -2;
        m_timer.start();
        tryFetch();
    }
}

void CameraFeed::stop() {
    m_timer.stop();
    if (m_mjpeg) m_mjpeg->abort();
    if (m_stream) m_stream->abort();
    if (m_h264) m_h264->reset();
    m_frameTimes.clear();
    m_fps = 0.0;
}

void CameraFeed::fetchOnce() { tryFetch(); }

void CameraFeed::startH264Stream(const QUrl &u, int nextModeOn404) {
    if (m_stream) return;
    auto *nam = new QNetworkAccessManager(this);
    QNetworkRequest req(u);
    req.setTransferTimeout(10000);
    req.setAttribute(QNetworkRequest::RedirectPolicyAttribute, QNetworkRequest::NoLessSafeRedirectPolicy);
    QNetworkReply *r = nam->get(req);
    m_stream = r;
    if (m_h264) m_h264->reset();
    auto checked = std::make_shared<bool>(false);
    connect(r, &QNetworkReply::readyRead, this, [this, r, nextModeOn404, checked] {
        const QByteArray chunk = r->readAll();
        if (chunk.isEmpty()) return;
        if (!*checked) {
            *checked = true;
            const int code = r->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
            const QString ct = r->header(QNetworkRequest::ContentTypeHeader).toString();
            const QByteArray trimmed = chunk.left(64).trimmed().toLower();
            if ((code >= 400) || ct.startsWith("text/html") || ct.startsWith("application/json") ||
                trimmed.startsWith("<!doctype") || trimmed.startsWith("<html") || trimmed.startsWith("{")) {
                m_mode = nextModeOn404;
                r->abort();
                QTimer::singleShot(0, this, &CameraFeed::tryFetch);
                return;
            }
        }
        m_source = "k2cam live";
        if (m_h264) m_h264->push(chunk);
    });
    connect(r, &QNetworkReply::finished, this, [this, r, nam, nextModeOn404, checked] {
        const int code = r->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
        const auto err = r->error();
        r->deleteLater();
        nam->deleteLater();
        if (err == QNetworkReply::OperationCanceledError) return;
        if (!*checked || code == 404 || code == 501 || code == 502 || code == 503 || err != QNetworkReply::NoError) {
            m_mode = nextModeOn404;
            if (m_timer.isActive()) QTimer::singleShot(100, this, &CameraFeed::tryFetch);
        }
    });
}

void CameraFeed::tryFetch() {
    if (m_busy || !m_app->api()->configured()) return;
    if (m_h264 && m_intervalMs <= 1000) {
        if (m_mode == -2) {
            startH264Stream(m_app->api()->url("/api/camera/stream.h264"), -1);
            return;
        }
        if (m_mode == -1) {
            QUrl u = m_app->api()->baseUrl();
            u.setScheme("http");
            u.setPort(8000);
            u.setPath("/stream.h264");
            u.setQuery(QString());
            startH264Stream(u, 0);
            return;
        }
    }
    if (m_mode < 0) m_mode = 0;
    if (m_mode == 3) {
        // try the stream/proxy again now and then: k2ctl may have been updated
        static int again = 0;
        if (++again % 10 == 0) m_mode = (m_h264 && m_intervalMs <= 1000) ? -2 : 0;
        else return;
    }
    if (m_mode == 0) {
        static int retryLive = 0;
        if (m_h264 && m_intervalMs <= 1000 && ++retryLive % 15 == 0) {
            m_mode = -2;
            tryFetch();
            return;
        }
    }
    if (m_mode == 2) {
        if (m_mjpeg) return;
        const QUrl u(m_app->settings().mjpeg);
        if (!u.isValid() || m_app->settings().mjpeg.isEmpty()) {
            m_mode = 3;
            emit failed("This k2ctl has no camera still endpoint and no MJPEG URL is set. Update the printer's k2ctl, or open the live view in the browser.");
            return;
        }
        m_source = "MJPEG " + u.host();
        auto *nam = new QNetworkAccessManager(this);
        QNetworkReply *r = nam->get(QNetworkRequest(u));
        m_mjpeg = r;
        m_buf.clear();
        connect(r, &QNetworkReply::readyRead, this, [this, r] {
            m_buf += r->readAll();
            for (;;) {
                const int soi = m_buf.indexOf("\xFF\xD8");
                if (soi < 0) {
                    m_buf.clear();
                    break;
                }
                const int eoi = m_buf.indexOf("\xFF\xD9", soi + 2);
                if (eoi < 0) {
                    if (soi > 0) m_buf.remove(0, soi);
                    break;
                }
                QImage img;
                if (img.loadFromData(QByteArray::fromRawData(m_buf.constData() + soi, eoi + 2 - soi), "JPEG")) {
                    recordFrame(img);
                }
                m_buf.remove(0, eoi + 2);
            }
            if (m_buf.size() > 8 * 1024 * 1024) m_buf.clear();
        });
        connect(r, &QNetworkReply::finished, this, [this, r, nam] {
            if (r->error() != QNetworkReply::NoError && r->error() != QNetworkReply::OperationCanceledError) emit failed("MJPEG stream: " + r->errorString());
            r->deleteLater();
            nam->deleteLater();
        });
        return;
    }
    m_busy = true;
    const QString path = m_mode == 0 ? QString("/api/camera/snapshot.jpg?w=%1").arg(m_w) : QString("/api/camera/capture.jpg");
    m_app->api()->getBytes(path, [this](const QByteArray &data, const QString &, const QString &err, int code) {
        m_busy = false;
        if (!err.isEmpty()) {
            if (m_mode == 0 && (code == 404 || code == 501)) {
                m_mode = 1;
                tryFetch();
                return;
            }
            if (m_mode == 1 && (code == 404 || code == 501 || code == 503)) {
                m_mode = 2;
                tryFetch();
                return;
            }
            emit failed(err);
            return;
        }
        QImage img;
        if (!img.loadFromData(data)) {
            emit failed("the camera answered with something that is not a picture");
            return;
        }
        m_source = m_mode == 0 ? "k2cam snapshot" : "printer capture (older k2ctl: no k2cam proxy)";
        recordFrame(img);
    }, this, 15000);
}

// ---- CameraPage --------------------------------------------------------------------------------

CameraPage::CameraPage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("Camera");
    auto *lay = new QVBoxLayout(this);
    lay->setContentsMargins(24, 16, 24, 20);
    lay->setSpacing(10);
    m_feed = new CameraFeed(app, this);
    m_feed->setWidth(1280);
    m_feed->setInterval(app->settings().cameraMs);

    auto *cardF = Viz::card(this);
    auto *cl = new QVBoxLayout(cardF);
    cl->setContentsMargins(12, 12, 12, 12);
    cl->setSpacing(10);
    m_stack = new QStackedWidget(cardF);
    m_view = new StillView(m_stack);
    m_view->setMessage("Waiting for the first picture");
    m_stack->addWidget(m_view);
#ifdef K2CTL_WEBENGINE
    m_web = new QWebEngineView(m_stack);
    m_web->settings()->setAttribute(QWebEngineSettings::PlaybackRequiresUserGesture, false);
    m_stack->addWidget(m_web);
#endif
    cl->addWidget(m_stack, 1);
    auto *hud = new QHBoxLayout;
    hud->setSpacing(10);
    m_hud = new QLabel(cardF);
    m_hud->setObjectName("k2Muted");
    m_hud->setFont(Viz::monoFont(11));
    hud->addWidget(m_hud, 1);
    hud->addWidget(new QLabel("every", cardF));
    m_interval = new QSpinBox(cardF);
    m_interval->setRange(250, 30000);
    m_interval->setSingleStep(250);
    m_interval->setSuffix(" ms");
    m_interval->setValue(app->settings().cameraMs);
    m_interval->setToolTip("At 1000 ms or below, streams live 15 fps H.264; above 1000 ms, polls stills at that interval");
    hud->addWidget(m_interval);
    m_pause = new QPushButton("Pause", cardF);
    m_pause->setCheckable(true);
    m_pause->setIcon(Symbols::icon("pause", Viz::Theme::current().ink2));
    hud->addWidget(m_pause);
    m_save = new QPushButton("Save Still...", cardF);
    m_save->setIcon(Symbols::icon("square.and.arrow.down", Viz::Theme::current().ink2));
    hud->addWidget(m_save);
#ifdef K2CTL_WEBENGINE
    m_live = new QPushButton("Live View", cardF);
    m_live->setCheckable(true);
    m_live->setToolTip("The dashboard's WebRTC live view, embedded (Qt WebEngine)");
#else
    m_live = new QPushButton("Live View in Browser", cardF);
    m_live->setToolTip("Open the dashboard's WebRTC live view in the browser");
#endif
    m_live->setIcon(Symbols::icon("play", Viz::Theme::current().accent));
    hud->addWidget(m_live);
    cl->addLayout(hud);
    lay->addWidget(cardF, 1);
    m_note = Viz::mutedLabel("Streams live 15 fps H.264 from k2cam (/api/camera/stream.h264) decoded in hardware on macOS. "
                             "Set the interval above 1000 ms to poll stills instead (/api/camera/snapshot.jpg).", this);
    lay->addWidget(m_note);

    connect(m_feed, &CameraFeed::frame, this, [this](const QImage &img) {
        m_view->setImage(img);
        updateHud();
    });
    connect(m_feed, &CameraFeed::failed, this, [this](const QString &why) {
        if (m_view->image().isNull()) m_view->setMessage("No picture: " + why);
        m_hud->setText(why);
    });
    connect(m_interval, &QSpinBox::valueChanged, this, [this](int v) { m_feed->setInterval(v); });
    connect(m_pause, &QPushButton::toggled, this, [this](bool on) {
        m_pause->setText(on ? "Resume" : "Pause");
        m_pause->setIcon(Symbols::icon(on ? "play" : "pause", Viz::Theme::current().ink2));
        if (on) m_feed->stop();
        else if (active()) m_feed->start();
    });
    connect(m_save, &QPushButton::clicked, this, [this] {
        if (m_view->image().isNull()) return;
        const QString def = QStandardPaths::writableLocation(QStandardPaths::PicturesLocation) + "/K2 " + QDateTime::currentDateTime().toString("yyyy-MM-dd HH.mm.ss") + ".jpg";
        const QString f = QFileDialog::getSaveFileName(this, "Save the still", def, "JPEG (*.jpg);;PNG (*.png)");
        if (f.isEmpty()) return;
        if (m_view->image().save(f)) Toast::show(this, "Saved " + f.section('/', -1), Toast::Success);
        else Toast::show(this, "Could not save " + f, Toast::Error);
    });
#ifdef K2CTL_WEBENGINE
    connect(m_live, &QPushButton::toggled, this, [this](bool on) {
        if (on) {
            QUrl u = m_app->api()->baseUrl();
            u.setPath("/camera");
            m_web->load(u);
            m_stack->setCurrentWidget(m_web);
            m_feed->stop();
        } else {
            m_web->setUrl(QUrl("about:blank"));
            m_stack->setCurrentWidget(m_view);
            if (active() && !m_pause->isChecked()) m_feed->start();
        }
    });
#else
    connect(m_live, &QPushButton::clicked, this, [this] {
        QUrl u = m_app->api()->baseUrl();
        u.setPath("/camera");
        QDesktopServices::openUrl(u);
    });
#endif
    m_age.setInterval(1000);
    connect(&m_age, &QTimer::timeout, this, &CameraPage::updateHud);
}

void CameraPage::updateHud() {
    QStringList l;
    if (!m_feed->source().isEmpty()) l << m_feed->source();
    if (m_feed->fps() >= 1.5) l << QString("%1 fps").arg(m_feed->fps(), 0, 'f', 1);
    else if (m_feed->lastFrame().isValid()) l << "picture " + fmtAge(m_feed->lastFrame().toUTC());
    if (!m_view->image().isNull()) l << QString("%1 x %2").arg(m_view->image().width()).arg(m_view->image().height());
    const QString text = l.join(QString::fromUtf8("  ·  "));
    if (m_hud->text() != text) m_hud->setText(text);
}

void CameraPage::setActive(bool on) {
    Page::setActive(on);
    if (on) {
        m_feed->setInterval(m_interval->value());
        if (!m_pause->isChecked()) {
#ifdef K2CTL_WEBENGINE
            if (!m_live->isChecked()) m_feed->start();
#else
            m_feed->start();
#endif
        }
        m_age.start();
    } else {
        m_feed->stop();
        m_age.stop();
#ifdef K2CTL_WEBENGINE
        if (m_live->isChecked()) m_live->setChecked(false);
#endif
    }
}

void CameraPage::refresh() { m_feed->fetchOnce(); }
