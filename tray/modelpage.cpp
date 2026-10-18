#include "modelpage.h"

#include <QCheckBox>
#include <QComboBox>
#include <QHBoxLayout>
#include <QJsonObject>
#include <QLabel>
#include <QMouseEvent>
#include <QNetworkReply>
#include <QPainter>
#include <QPainterPath>
#include <QProgressBar>
#include <QThread>
#include <QToolButton>
#include <QUrl>
#include <QVBoxLayout>
#include <cstring>

#include "symbols.h"
#include "theme.h"
#include "tray.h"
#include "util.h"

// ---- ToolpathView ------------------------------------------------------------------------------

ToolpathView::ToolpathView(QWidget *parent) : QWidget(parent) {
    setSizePolicy(QSizePolicy::Expanding, QSizePolicy::Expanding);
    setMinimumSize(320, 240);
    setCursor(Qt::OpenHandCursor);
    m_orbit.setInterval(80);
    connect(&m_orbit, &QTimer::timeout, this, [this] { setAzimuth(m_az + 0.6); });
}

ToolpathView::~ToolpathView() { tp_free(m_tp); }

void ToolpathView::setToolpath(toolpath_t *tp) {
    tp_free(m_tp);
    m_tp = tp;
    m_printed = tp ? tp->n : 0;
    m_dirty = true;
    update();
}

void ToolpathView::setPrinted(quint32 i) {
    if (m_tp && i > m_tp->n) i = m_tp->n;
    if (i == m_printed) return;
    m_printed = i;
    m_dirty = true;
    update();
}

void ToolpathView::setTop(bool top) {
    if (m_top == top) return;
    m_top = top;
    m_dirty = true;
    update();
}

void ToolpathView::setAzimuth(double deg) {
    while (deg >= 360) deg -= 360;
    while (deg < 0) deg += 360;
    m_az = deg;
    m_dirty = true;
    update();
}

void ToolpathView::setOrbit(bool on) {
    if (on && !m_top) m_orbit.start();
    else m_orbit.stop();
}

void ToolpathView::resizeEvent(QResizeEvent *) { m_dirty = true; }

void ToolpathView::mousePressEvent(QMouseEvent *e) {
    m_drag = e->pos();
    m_dragAz = m_az;
    setCursor(Qt::ClosedHandCursor);
}

void ToolpathView::mouseMoveEvent(QMouseEvent *e) {
    if (!(e->buttons() & Qt::LeftButton) || m_top) return;
    setAzimuth(m_dragAz - (e->pos().x() - m_drag.x()) * 0.4);
}

void ToolpathView::render() {
    const qreal dpr = devicePixelRatioF();
    int w = int(width() * dpr), h = int(height() * dpr);
    w = qBound(32, w, 2400);
    h = qBound(32, h, 2400);
    if (m_img.width() != w || m_img.height() != h) {
        m_img = QImage(w, h, QImage::Format_RGB32);
        m_img.setDevicePixelRatio(dpr);
    }
    view_t v;
    std::memset(&v, 0, sizeof v);
    v.w = w;
    v.h = h;
    v.px = reinterpret_cast<uint32_t *>(m_img.bits());
    v.top = m_top ? 1 : 0;
    v.az = float(m_az);
    if (m_orbit.isActive() && !m_top) view_fit_orbit(&v, m_tp);
    else view_fit(&v, m_tp);
    view_clear(&v);
    if (!m_tp || !m_tp->n) {
        m_dirty = false;
        return;
    }
    view_grid(&v, m_tp);
    // the ghost of what is still to come, then the printed part, then the newest extrusion hot
    view_draw(&v, m_tp, 0, m_tp->n, m_printed);
    if (m_printed > 0 && m_printed < m_tp->n) {
        const quint32 hotN = qMin<quint32>(m_printed, 400);
        view_draw_ex(&v, m_tp, m_printed - hotN, m_printed, m_printed, 1, true);
    }
    m_dirty = false;
}

void ToolpathView::paintEvent(QPaintEvent *) {
    const Viz::Theme t = Viz::Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    QPainterPath clip;
    clip.addRoundedRect(QRectF(rect()).adjusted(0.5, 0.5, -0.5, -0.5), 9, 9);
    p.setClipPath(clip);
    if (m_dirty) render();
    p.drawImage(rect(), m_img);
    if (!m_tp || !m_tp->n) {
        p.setPen(t.dim);
        p.drawText(rect(), Qt::AlignCenter, "No toolpath loaded");
    }
    p.setClipping(false);
    p.setPen(QPen(t.border, 1));
    p.setBrush(Qt::NoBrush);
    p.drawPath(clip);
}

// ---- ModelPage ---------------------------------------------------------------------------------

static QToolButton *segment(QWidget *parent, const QString &text, const char *pos) {
    auto *b = new QToolButton(parent);
    b->setObjectName("k2Segment");
    b->setProperty("seg", QString::fromLatin1(pos));
    b->setText(text);
    b->setCheckable(true);
    b->setAutoExclusive(true);
    return b;
}

ModelPage::ModelPage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("Model");
    auto *lay = new QVBoxLayout(this);
    lay->setContentsMargins(24, 16, 24, 20);
    lay->setSpacing(10);
    auto *cardF = Viz::card(this);
    auto *cl = new QVBoxLayout(cardF);
    cl->setContentsMargins(12, 12, 12, 12);
    cl->setSpacing(10);
    auto *bar = new QHBoxLayout;
    bar->setSpacing(8);
    m_file = new QLabel(cardF);
    QFont ff = m_file->font();
    ff.setPixelSize(14);
    ff.setWeight(QFont::DemiBold);
    m_file->setFont(ff);
    bar->addWidget(m_file, 1);
    m_files = new QComboBox(cardF);
    m_files->setMinimumWidth(220);
    m_files->setToolTip("Preview any gcode file on the printer (while nothing prints, or to look ahead)");
    bar->addWidget(m_files);
    auto *segs = new QHBoxLayout;
    segs->setSpacing(0);
    m_iso = segment(cardF, "Iso", "first");
    m_topB = segment(cardF, "Top", "last");
    m_iso->setChecked(true);
    segs->addWidget(m_iso);
    segs->addWidget(m_topB);
    bar->addLayout(segs);
    m_orbit = new QCheckBox("Orbit", cardF);
    bar->addWidget(m_orbit);
    auto *reload = new QToolButton(cardF);
    reload->setIcon(Symbols::icon("arrow.clockwise", Viz::Theme::current().ink2));
    reload->setAutoRaise(true);
    reload->setToolTip("Load the file again");
    bar->addWidget(reload);
    cl->addLayout(bar);
    m_view = new ToolpathView(cardF);
    cl->addWidget(m_view, 1);
    m_loading = new QProgressBar(cardF);
    m_loading->setRange(0, 0);
    m_loading->setFixedHeight(4);
    m_loading->setTextVisible(false);
    m_loading->hide();
    cl->addWidget(m_loading);
    m_info = new QLabel(cardF);
    m_info->setObjectName("k2Muted");
    m_info->setFont(Viz::monoFont(11));
    m_info->setWordWrap(true);
    cl->addWidget(m_info);
    lay->addWidget(cardF, 1);
    m_note = Viz::mutedLabel("The file is read from the printer once and drawn by openk2's toolpath rasteriser; the printed part follows the file position "
                             "k2ctl reports (job.file_progress), the newest extrusion is drawn hot. Drag to turn the iso view.", this);
    lay->addWidget(m_note);

    connect(m_iso, &QToolButton::toggled, this, [this](bool on) {
        m_view->setTop(!on);
        m_view->setOrbit(on && m_orbit->isChecked());
    });
    connect(m_orbit, &QCheckBox::toggled, this, [this](bool on) { m_view->setOrbit(on && m_iso->isChecked()); });
    connect(reload, &QToolButton::clicked, this, [this] {
        const QString f = m_loaded.isEmpty() ? m_loadingFile : m_loaded;
        m_loaded.clear();
        if (!f.isEmpty()) load(f);
        else applyStatus();
    });
    connect(m_files, QOverload<int>::of(&QComboBox::activated), this, [this](int i) {
        const QString f = m_files->itemData(i).toString();
        if (f.isEmpty()) {
            m_previewing = false;
            m_loaded.clear();
            applyStatus();
            return;
        }
        m_previewing = true;
        load(f);
    });
    connect(app, &TrayApp::statusUpdated, this, &ModelPage::applyStatus);
}

ModelPage::~ModelPage() {
    if (m_reply) m_reply->abort();
}

void ModelPage::setActive(bool on) {
    Page::setActive(on);
    if (on) {
        fetchFiles();
        applyStatus();
        m_view->setOrbit(m_orbit->isChecked() && m_iso->isChecked());
    } else {
        m_view->setOrbit(false);
    }
}

void ModelPage::refresh() {
    fetchFiles();
    m_loaded.clear();
    applyStatus();
}

void ModelPage::fetchFiles() {
    m_app->api()->get("/api/files", [this](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty() || !v.isArray()) return;
        m_fileList = v.toArray();
        const QString cur = m_files->currentData().toString();
        m_files->blockSignals(true);
        m_files->clear();
        m_files->addItem("Follow the print", QString());
        for (const QJsonValue &fv : m_fileList) {
            const QJsonObject f = fv.toObject();
            m_files->addItem(QString("%1  (%2)").arg(f.value("path").toString(), fmtBytes(f.value("size").toDouble())), f.value("path").toString());
        }
        const int at = m_files->findData(cur);
        m_files->setCurrentIndex(at < 0 ? 0 : at);
        m_files->blockSignals(false);
    }, this);
}

void ModelPage::applyStatus() {
    if (!active()) return;
    const QJsonObject job = jobOf(m_app->status());
    const QString s = m_app->state();
    QString file = job.value("file").toString();
    if (!m_previewing) {
        if (file.isEmpty() && !m_fileList.isEmpty()) file = m_fileList.first().toObject().value("path").toString();
        if (!file.isEmpty() && file != m_loaded && file != m_loadingFile) load(file);
    }
    const toolpath_t *tp = m_view->toolpath();
    if (!tp) return;
    if (!m_previewing && m_loaded == job.value("file").toString() && isActiveJob(s) && job.value("file_progress").isDouble()) {
        const double fp = qBound(0.0, job.value("file_progress").toDouble() / 100.0, 1.0);
        const quint64 pos = quint64(double(tp->bytes) * fp);
        m_view->setPrinted(tp_index_at(tp, uint32_t(qMin<quint64>(pos, 0xffffffffu))));
    } else {
        m_view->setPrinted(tp->n);
    }
    updateInfo();
}

void ModelPage::load(const QString &file) {
    if (m_reply) m_reply->abort();
    m_loadingFile = file;
    m_loading->show();
    m_file->setText(file.section('/', -1));
    m_info->setText("Loading " + file + " from the printer...");
    const QString path = "/api/files/gcode?path=" + QString::fromUtf8(QUrl::toPercentEncoding(file));
    m_reply = m_app->api()->getBytes(path, [this, file](const QByteArray &data, const QString &, const QString &err, int) {
        if (file != m_loadingFile) return;
        if (!err.isEmpty()) {
            m_loading->hide();
            m_loadingFile.clear();
            m_info->setText("Could not read " + file + ": " + err);
            return;
        }
        // parse off the GUI thread: a 20 MB file takes a moment
        QPointer<ModelPage> self(this);
        QThread *th = QThread::create([self, data, file] {
            gparse_t *g = tp_parse_begin();
            if (!g) return;
            const qsizetype chunk = 1 << 20;
            for (qsizetype off = 0; off < data.size(); off += chunk) tp_parse_feed(g, data.constData() + off, uint32_t(qMin(chunk, data.size() - off)));
            toolpath_t *tp = tp_parse_end(g);
            QMetaObject::invokeMethod(qApp, [self, tp, file] {
                if (self) self->parsed(tp, file);
                else tp_free(tp);
            }, Qt::QueuedConnection);
        });
        connect(th, &QThread::finished, th, &QObject::deleteLater);
        th->start();
    }, this, 180000);
}

void ModelPage::parsed(toolpath_t *tp, const QString &file) {
    m_loading->hide();
    if (file != m_loadingFile) {
        tp_free(tp);
        return;
    }
    m_loadingFile.clear();
    m_loaded = file;
    m_view->setToolpath(tp);
    applyStatus();
    updateInfo();
}

void ModelPage::updateInfo() {
    const toolpath_t *tp = m_view->toolpath();
    if (!tp) return;
    QStringList l;
    l << QString("%1 segments").arg(Viz::fmtCount(tp->n)) << QString("%1 layers").arg(tp->nl);
    if (tp->n) {
        const int layer = tp_layer_of(tp, m_view->printed() ? m_view->printed() - 1 : 0) + 1;
        if (m_view->printed() < tp->n) l << QString("printed to layer %1").arg(layer) << QString("%1%").arg(100.0 * m_view->printed() / tp->n, 0, 'f', 1);
        else l << (m_previewing ? QString("preview") : QString("whole file"));
    }
    l << QString("%1 x %2 x %3 mm").arg(tp->bbox[3] - tp->bbox[0], 0, 'f', 0).arg(tp->bbox[4] - tp->bbox[1], 0, 'f', 0).arg(tp->bbox[5] - tp->bbox[2], 0, 'f', 1);
    if (tp->est_s > 0) l << "slicer " + fmtHm(tp->est_s);
    if (tp->ntool_color > 0) l << QString("%1 colour%2").arg(tp->ntool_color).arg(tp->ntool_color == 1 ? "" : "s");
    l << fmtBytes(double(tp->bytes));
    if (tp->truncated) l << "segment cap reached: the end of the file is not drawn";
    m_info->setText(l.join(QString::fromUtf8("  ·  ")));
}
