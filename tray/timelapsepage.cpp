#include "timelapsepage.h"

#include <QFileDialog>
#include <QHBoxLayout>
#include <QLabel>
#include <QPushButton>
#include <QSlider>
#include <QStandardPaths>
#include <QVBoxLayout>

#include "camerapage.h"
#include "symbols.h"
#include "theme.h"
#include "toast.h"
#include "tray.h"
#include "util.h"

TimelapsePage::TimelapsePage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("Timelapse");
    const Viz::Theme t = Viz::Theme::current();
    auto *lay = new QVBoxLayout(this);
    lay->setContentsMargins(24, 16, 24, 20);
    lay->setSpacing(10);
    m_banner = new QLabel(this);
    m_banner->setObjectName("k2Muted");
    m_banner->setWordWrap(true);
    m_banner->setContentsMargins(14, 10, 14, 10);
    m_banner->hide();
    lay->addWidget(m_banner);
    auto *cardF = Viz::card(this);
    auto *cl = new QVBoxLayout(cardF);
    cl->setContentsMargins(12, 12, 12, 12);
    cl->setSpacing(10);
    m_view = new StillView(cardF);
    m_view->setMessage("No timelapse frames yet");
    cl->addWidget(m_view, 1);
    auto *row = new QHBoxLayout;
    row->setSpacing(10);
    m_play = new QPushButton("Pause", cardF);
    m_play->setIcon(Symbols::icon("pause", t.ink2));
    row->addWidget(m_play);
    m_scrub = new QSlider(Qt::Horizontal, cardF);
    m_scrub->setRange(0, 0);
    m_scrub->setToolTip("Scrub through the frames so far");
    row->addWidget(m_scrub, 1);
    m_count = new QLabel("0 / 0", cardF);
    m_count->setFont(Viz::monoFont(11));
    m_count->setObjectName("k2Muted");
    row->addWidget(m_count);
    m_latest = new QPushButton("Newest", cardF);
    row->addWidget(m_latest);
    m_save = new QPushButton("Save Frame as Image...", cardF);
    m_save->setIcon(Symbols::icon("square.and.arrow.down", t.ink2));
    row->addWidget(m_save);
    cl->addLayout(row);
    m_info = new QLabel(cardF);
    m_info->setObjectName("k2Muted");
    m_info->setFont(Viz::monoFont(11));
    m_info->setWordWrap(true);
    cl->addWidget(m_info);
    lay->addWidget(cardF, 1);
    lay->addWidget(Viz::mutedLabel("k2cam keeps one keyframe per layer while a print runs and renders the MP4 at the end. These are those frames, fetched as they appear, "
                                   "looping at 6 fps with a hold on the newest.", this));

    m_poll.setInterval(5000);
    connect(&m_poll, &QTimer::timeout, this, &TimelapsePage::pollFrames);
    m_tick.setInterval(1000 / 6);
    connect(&m_tick, &QTimer::timeout, this, &TimelapsePage::tick);
    connect(m_play, &QPushButton::clicked, this, [this] {
        m_playing = !m_playing;
        m_play->setText(m_playing ? "Pause" : "Play");
        m_play->setIcon(Symbols::icon(m_playing ? "pause" : "play", Viz::Theme::current().ink2));
        if (m_playing) m_tick.start();
    });
    connect(m_latest, &QPushButton::clicked, this, [this] {
        if (m_frames) showFrame(m_frames - 1);
    });
    connect(m_scrub, &QSlider::sliderPressed, this, [this] { m_scrubbing = true; });
    connect(m_scrub, &QSlider::sliderReleased, this, [this] { m_scrubbing = false; });
    connect(m_scrub, &QSlider::valueChanged, this, [this](int v) {
        if (m_scrubbing || !m_playing) showFrame(v);
    });
    connect(m_save, &QPushButton::clicked, this, [this] {
        if (!m_frames) return;
        const int n = m_at;
        const QString def = QStandardPaths::writableLocation(QStandardPaths::PicturesLocation) + QString("/%1 frame %2.jpg").arg(m_meta.value("name").toString("timelapse")).arg(n);
        const QString f = QFileDialog::getSaveFileName(this, "Save the frame", def, "JPEG (*.jpg);;PNG (*.png)");
        if (f.isEmpty()) return;
        // the full-size frame, not the 640 px copy on screen
        m_app->api()->getBytes(QString("/api/timelapse/frame/%1.jpg").arg(n), [this, f, n](const QByteArray &data, const QString &, const QString &err, int) {
            QImage img;
            if (err.isEmpty()) img.loadFromData(data);
            if (img.isNull()) img = m_cache.value(n);
            if (img.isNull() || !img.save(f)) Toast::show(this, "Could not save the frame: " + err, Toast::Error);
            else Toast::show(this, "Saved " + f.section('/', -1), Toast::Success);
        }, this, 30000);
    });
}

void TimelapsePage::setActive(bool on) {
    Page::setActive(on);
    if (on) {
        m_poll.start();
        pollFrames();
        if (m_playing) m_tick.start();
    } else {
        m_poll.stop();
        m_tick.stop();
    }
}

void TimelapsePage::refresh() { pollFrames(); }

void TimelapsePage::pollFrames() {
    m_app->api()->get("/api/timelapse/frames", [this](const QJsonValue &v, const QString &err, int code) {
        if (!err.isEmpty()) {
            m_unavailable = true;
            m_banner->setText(code == 404 ? "This k2ctl has no timelapse endpoint yet (GET /api/timelapse/frames). Update the printer's k2ctl to see the frames k2cam keeps during a print."
                                          : "Timelapse: " + err);
            m_banner->show();
            m_view->setMessage(code == 404 ? QString("Not available on this k2ctl") : err);
            return;
        }
        m_unavailable = false;
        m_banner->hide();
        m_meta = v.toObject();
        const QString job = m_meta.value("name").toString();
        const int frames = m_meta.value("frames").toInt();
        if (job != m_job) {
            m_job = job;
            m_cache.clear();
            m_at = 0;
        }
        m_frames = frames;
        m_scrub->setRange(0, qMax(0, frames - 1));
        if (!frames) m_view->setMessage(job.isEmpty() ? QString("No print is being recorded") : QString("No frames yet"));
        updateInfo();
        fetchNext();
    }, this);
}

// Frames arrive one at a time, newest missing first so the loop has something fresh.
void TimelapsePage::fetchNext() {
    if (m_fetchBusy || m_unavailable) return;
    int want = -1;
    for (int i = m_frames - 1; i >= 0; --i)
        if (!m_cache.contains(i)) {
            want = i;
            break;
        }
    if (want < 0) return;
    m_fetchBusy = true;
    m_fetching = want;
    const QString job = m_job;
    m_app->api()->getBytes(QString("/api/timelapse/frame/%1.jpg?w=640").arg(want), [this, want, job](const QByteArray &data, const QString &, const QString &err, int) {
        m_fetchBusy = false;
        if (job != m_job) return;
        QImage img;
        if (err.isEmpty() && img.loadFromData(data)) {
            m_cache.insert(want, img);
            if (m_cache.size() == 1 || want == m_at) showFrame(want);
        } else {
            // a frame that will not come (429 while k2cam decodes, 404 at the edge): leave a hole
            m_cache.insert(want, QImage());
        }
        updateInfo();
        QTimer::singleShot(err.isEmpty() ? 30 : 600, this, &TimelapsePage::fetchNext);
    }, this, 20000);
}

void TimelapsePage::showFrame(int i) {
    if (!m_frames) return;
    i = qBound(0, i, m_frames - 1);
    m_at = i;
    const QImage img = m_cache.value(i);
    if (!img.isNull()) m_view->setImage(img);
    m_view->setCaption(QString("frame %1 / %2").arg(i + 1).arg(m_frames));
    m_count->setText(QString("%1 / %2").arg(i + 1).arg(m_frames));
    if (!m_scrubbing) {
        m_scrub->blockSignals(true);
        m_scrub->setValue(i);
        m_scrub->blockSignals(false);
    }
}

void TimelapsePage::tick() {
    if (!m_playing || m_scrubbing || !m_frames) return;
    int next = m_at + 1;
    // skip frames not fetched yet; the newest holds for 1.5 s before the loop restarts
    int guard = 0;
    while (next < m_frames && m_cache.value(next).isNull() && !m_cache.contains(next) && guard++ < m_frames) ++next;
    if (next >= m_frames) {
        if (m_at != m_frames - 1) showFrame(m_frames - 1);
        m_tick.stop();
        QTimer::singleShot(1500, this, [this] {
            if (m_playing && active()) {
                showFrame(0);
                m_tick.start();
            }
        });
        return;
    }
    showFrame(next);
}

void TimelapsePage::updateInfo() {
    QStringList l;
    if (!m_meta.value("name").toString().isEmpty()) l << m_meta.value("name").toString();
    l << QString("%1 frame%2 so far").arg(m_frames).arg(m_frames == 1 ? "" : "s");
    int have = 0;
    for (auto it = m_cache.cbegin(); it != m_cache.cend(); ++it) have += !it.value().isNull();
    if (have < m_frames) l << QString("%1 fetched").arg(have);
    if (m_meta.value("active").toBool()) l << "recording";
    if (m_meta.value("missed").toInt()) l << QString("%1 missed").arg(m_meta.value("missed").toInt());
    const QDateTime started = parseTime(m_meta.value("started")), last = parseTime(m_meta.value("last_frame"));
    if (started.isValid()) l << "started " + started.toLocalTime().toString("HH:mm");
    if (last.isValid()) l << "newest " + fmtAge(last.toUTC());
    if (m_meta.value("width").toInt()) l << QString("%1 x %2").arg(m_meta.value("width").toInt()).arg(m_meta.value("height").toInt());
    m_info->setText(l.join(QString::fromUtf8("  ·  ")));
}
