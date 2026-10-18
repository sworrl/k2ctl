#include "overview.h"

#include <QGridLayout>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QLabel>
#include <QMouseEvent>
#include <QPushButton>
#include <QScrollArea>
#include <QVBoxLayout>

#include "camerapage.h"
#include "symbols.h"
#include "theme.h"
#include "tray.h"
#include "util.h"

// ---- TempTile ----------------------------------------------------------------------------------

TempTile::TempTile(const QString &key, const QString &name, QWidget *parent) : QFrame(parent), m_key(key) {
    setObjectName("k2Tile");
    setCursor(Qt::PointingHandCursor);
    auto *l = new QVBoxLayout(this);
    l->setContentsMargins(14, 12, 14, 12);
    l->setSpacing(4);
    const Viz::Theme t = Viz::Theme::current();
    auto *head = new QHBoxLayout;
    head->setSpacing(6);
    auto *dot = new QLabel(this);
    dot->setFixedSize(8, 8);
    dot->setStyleSheet(QString("background: %1; border-radius: 4px;").arg(t.seriesColor(key).name()));
    auto *nm = new Viz::MicroHeader(name, this);
    head->addWidget(dot, 0, Qt::AlignVCenter);
    head->addWidget(nm, 1);
    l->addLayout(head);
    m_value = new QLabel("-", this);
    m_value->setObjectName("k2Big");
    m_value->setFont(Viz::monoFont(26, true));
    m_target = new QLabel(this);
    m_target->setObjectName("k2Muted");
    m_target->setFont(Viz::monoFont(11));
    l->addWidget(m_value);
    l->addWidget(m_target);
    m_spark = new Charts::TimeChart(this, true);
    m_spark->setFixedHeight(40);
    l->addWidget(m_spark);
}

void TempTile::setReading(double actual, double target, double maxC, bool known) {
    const Viz::Theme t = Viz::Theme::current();
    if (!known) {
        m_value->setText("-");
        m_target->setText("not reported");
        return;
    }
    m_value->setText(degrees(actual));
    m_value->setStyleSheet(QString("color: %1;").arg(t.seriesColor(m_key).name()));
    QString tg = target > 0 ? QString::fromUtf8("target %1°").arg(target, 0, 'f', 0) : QString("no target");
    if (maxC > 0) tg += QString::fromUtf8("  ·  max %1°").arg(maxC, 0, 'f', 0);
    m_target->setText(tg);
    setAccessibleName(QString("%1 %2, %3").arg(m_key, degrees(actual), tg));
}

void TempTile::setHistory(const QVector<Charts::Point> &actual, const QVector<Charts::Point> &target) {
    const Viz::Theme t = Viz::Theme::current();
    QVector<Charts::Series> s;
    s << Charts::Series{m_key, actual, t.seriesColor(m_key)};
    bool anyTarget = false;
    for (const Charts::Point &p : target) anyTarget = anyTarget || p.v > 0;
    if (anyTarget) s << Charts::Series{m_key + " target", target, t.seriesColor(m_key)};
    m_spark->setSeries(s, [](double v) { return degrees(v); }, "no history yet");
}

void TempTile::mouseReleaseEvent(QMouseEvent *e) {
    if (e->button() == Qt::LeftButton) emit clicked();
}

// ---- OverviewPage ------------------------------------------------------------------------------

static QFrame *tileCard(QWidget *parent, const QString &header, QLabel **value, QLabel **sub, Viz::MicroHeader **head = nullptr) {
    auto *f = new QFrame(parent);
    f->setObjectName("k2Tile");
    auto *l = new QVBoxLayout(f);
    l->setContentsMargins(14, 12, 14, 12);
    l->setSpacing(4);
    auto *h = new Viz::MicroHeader(header, f);
    l->addWidget(h);
    if (head) *head = h;
    *value = new QLabel("-", f);
    (*value)->setObjectName("k2Value");
    *sub = new QLabel(f);
    (*sub)->setObjectName("k2Muted");
    (*sub)->setWordWrap(true);
    l->addWidget(*value);
    l->addWidget(*sub);
    l->addStretch(1);
    return f;
}

OverviewPage::OverviewPage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("Overview");
    const Viz::Theme t = Viz::Theme::current();
    auto *outer = new QVBoxLayout(this);
    outer->setContentsMargins(0, 0, 0, 0);
    auto *scroll = new QScrollArea(this);
    scroll->setObjectName("k2Scroll");
    scroll->setWidgetResizable(true);
    scroll->setFrameShape(QFrame::NoFrame);
    auto *page = new QWidget(scroll);
    auto *lay = new QVBoxLayout(page);
    lay->setContentsMargins(24, 16, 24, 24);
    lay->setSpacing(14);
    scroll->setWidget(page);
    outer->addWidget(scroll);

    // ---- the job card
    auto *job = Viz::card(page);
    auto *jl = new QHBoxLayout(job);
    jl->setContentsMargins(20, 18, 20, 18);
    jl->setSpacing(22);
    m_ring = new Viz::ProgressRing(job, 132);
    jl->addWidget(m_ring, 0, Qt::AlignTop);
    auto *col = new QVBoxLayout;
    col->setSpacing(5);
    col->addWidget(new Viz::MicroHeader("Job", job));
    auto *row = new QHBoxLayout;
    row->setSpacing(10);
    m_title = new QLabel(job);
    QFont tf = m_title->font();
    tf.setPixelSize(19);
    tf.setWeight(QFont::DemiBold);
    m_title->setFont(tf);
    m_title->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_pill = new QLabel(job);
    row->addWidget(m_title);
    row->addWidget(m_pill, 0, Qt::AlignVCenter);
    row->addStretch(1);
    col->addLayout(row);
    m_headline = new QLabel(job);
    QFont hf = m_headline->font();
    hf.setPixelSize(14);
    hf.setWeight(QFont::Medium);
    m_headline->setFont(hf);
    col->addWidget(m_headline);
    m_detail = new QLabel(job);
    m_detail->setObjectName("k2Muted");
    m_detail->setWordWrap(true);
    col->addWidget(m_detail);
    m_fans = new QLabel(job);
    m_fans->setObjectName("k2Dim");
    m_fans->setFont(Viz::monoFont(11));
    col->addWidget(m_fans);
    col->addSpacing(6);
    auto *acts = new QHBoxLayout;
    acts->setSpacing(8);
    m_pause = new QPushButton("Pause", job);
    m_cancel = new QPushButton("Cancel Print...", job);
    m_cancel->setObjectName("k2Danger");
    m_light = new QPushButton("Chamber Light", job);
    m_light->setCheckable(true);
    m_recFans = new QPushButton("Recommended Fans", job);
    for (QPushButton *b : {m_pause, m_cancel, m_light, m_recFans}) acts->addWidget(b);
    acts->addStretch(1);
    col->addLayout(acts);
    jl->addLayout(col, 1);
    lay->addWidget(job);

    // ---- the two columns: temperatures and boxes left, camera and printer right
    auto *grid = new QGridLayout;
    grid->setHorizontalSpacing(14);
    grid->setVerticalSpacing(14);
    auto *tempsCard = Viz::card(page);
    auto *tl = new QVBoxLayout(tempsCard);
    tl->setContentsMargins(16, 14, 16, 16);
    tl->setSpacing(10);
    tl->addWidget(new Viz::MicroHeader("Temperatures", tempsCard, "last 30 min"));
    auto *tiles = new QGridLayout;
    tiles->setSpacing(10);
    int i = 0;
    for (const auto &kv : QVector<QPair<QString, QString>>{{"nozzle", "Nozzle"}, {"bed", "Bed"}, {"chamber", "Chamber"}}) {
        auto *tile = new TempTile(kv.first, kv.second, tempsCard);
        connect(tile, &TempTile::clicked, this, [this] { emit navigate("sensors"); });
        tiles->addWidget(tile, 0, i);
        tiles->setColumnStretch(i++, 1);
        m_tiles << tile;
    }
    tl->addLayout(tiles);
    auto *lower = new QHBoxLayout;
    lower->setSpacing(10);
    QFrame *cfsTile = tileCard(tempsCard, "CFS", &m_cfsValue, &m_cfsSub, &m_cfsHead);
    cfsTile->setCursor(Qt::PointingHandCursor);
    cfsTile->installEventFilter(this);
    cfsTile->setProperty("k2Navigate", "cfs");
    QFrame *prTile = tileCard(tempsCard, "Printer", &m_printerValue, &m_printerSub);
    prTile->setCursor(Qt::PointingHandCursor);
    prTile->installEventFilter(this);
    prTile->setProperty("k2Navigate", "about");
    lower->addWidget(cfsTile, 1);
    lower->addWidget(prTile, 1);
    tl->addLayout(lower);
    grid->addWidget(tempsCard, 0, 0);

    auto *camCard = Viz::card(page);
    auto *cl = new QVBoxLayout(camCard);
    cl->setContentsMargins(16, 14, 16, 16);
    cl->setSpacing(10);
    cl->addWidget(new Viz::MicroHeader("Camera", camCard, "live"));
    m_still = new StillView(camCard);
    m_still->setMessage("Waiting for the first picture");
    m_still->setCursor(Qt::PointingHandCursor);
    m_still->installEventFilter(this);
    m_still->setProperty("k2Navigate", "camera");
    cl->addWidget(m_still, 1);
    m_camInfo = new QLabel(camCard);
    m_camInfo->setObjectName("k2Dim");
    m_camInfo->setFont(Viz::monoFont(11));
    cl->addWidget(m_camInfo);
    grid->addWidget(camCard, 0, 1);
    grid->setColumnStretch(0, 11);
    grid->setColumnStretch(1, 9);
    lay->addLayout(grid);
    lay->addStretch(1);

    m_feed = new CameraFeed(app, this);
    m_feed->setWidth(640);
    m_feed->setInterval(1000);
    connect(m_feed, &CameraFeed::frame, this, [this](const QImage &img) {
        m_still->setImage(img);
        QString info = m_feed->source();
        if (m_feed->fps() >= 1.5) info += QString::fromUtf8("  ·  %1 fps").arg(m_feed->fps(), 0, 'f', 0);
        info += QString::fromUtf8("  ·  ") + QDateTime::currentDateTime().toString("HH:mm:ss");
        if (m_camInfo->text() != info) m_camInfo->setText(info);
    });
    connect(m_feed, &CameraFeed::failed, this, [this](const QString &why) {
        if (m_still->image().isNull()) m_still->setMessage(why);
        m_camInfo->setText(why);
    });

    connect(m_pause, &QPushButton::clicked, this, [this] {
        if (m_app->state() == "printing") m_app->pausePrint(this);
        else m_app->resumePrint(this);
    });
    connect(m_cancel, &QPushButton::clicked, this, [this] { m_app->cancelPrint(this); });
    connect(m_light, &QPushButton::clicked, this, [this](bool on) { m_app->setLight(on); });
    connect(m_recFans, &QPushButton::clicked, m_app, &TrayApp::applyRecommendedFans);
    connect(app, &TrayApp::statusUpdated, this, &OverviewPage::applyStatus);
    connect(app, &TrayApp::connectionChanged, this, &OverviewPage::applyStatus);
    connect(app, &TrayApp::versionUpdated, this, &OverviewPage::applyStatus);
    m_history.setInterval(10000);
    connect(&m_history, &QTimer::timeout, this, &OverviewPage::fetchHistory);
    (void)t;
    applyStatus();
}

bool OverviewPage::eventFilter(QObject *o, QEvent *e) {
    if (e->type() == QEvent::MouseButtonRelease) {
        const QString d = o->property("k2Navigate").toString();
        if (!d.isEmpty()) {
            emit navigate(d);
            return true;
        }
    }
    return Page::eventFilter(o, e);
}

void OverviewPage::setActive(bool on) {
    Page::setActive(on);
    if (on) {
        m_feed->start();
        m_history.start();
        fetchHistory();
    } else {
        m_feed->stop();
        m_history.stop();
    }
}

void OverviewPage::refresh() {
    fetchHistory();
    m_feed->fetchOnce();
}

void OverviewPage::fetchHistory() {
    m_app->api()->get("/api/temps/history", [this](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty()) return;
        const QJsonArray samples = v.toObject().value("samples").toArray();
        const double cutoff = QDateTime::currentSecsSinceEpoch() - 30 * 60;
        for (TempTile *tile : m_tiles) {
            QVector<Charts::Point> a, tg;
            for (const QJsonValue &sv : samples) {
                const QJsonObject s = sv.toObject();
                const double t = s.value("t").toDouble();
                if (t < cutoff) continue;
                const QJsonArray pair = s.value("v").toObject().value(tile->key()).toArray();
                if (pair.size() < 1) continue;
                a << Charts::Point{t, pair.at(0).toDouble()};
                if (pair.size() > 1) tg << Charts::Point{t, pair.at(1).toDouble()};
            }
            tile->setHistory(a, tg);
        }
    }, this);
}

void OverviewPage::applyStatus() {
    const Viz::Theme t = Viz::Theme::current();
    const QJsonObject st = m_app->status();
    const QJsonObject job = jobOf(st);
    const QString s = m_app->state();
    const double p = jobProgress(job);
    const bool active = isActiveJob(s);
    QString center = p >= 0 && (active || s == "complete") ? QString("%1%").arg(int(p * 100)) : QString("--");
    if (s == "offline") center = "off";
    if (s == "standby") center = "idle";
    QString l1;
    if (active && job.value("time_left_s").toInt() > 0) l1 = fmtDur(job.value("time_left_s").toInt()) + " left";
    if (s == "paused") l1 = "paused";
    m_ring->setData(active || s == "complete" ? p : -1, s, center, l1, QString());
    const QString title = jobTitle(job);
    m_title->setText(title.isEmpty() ? (s == "offline" ? QString("Not connected") : QString("Nothing printing")) : title);
    Viz::pill(m_pill, stateText(s), t.stateColor(s));
    QStringList head;
    if (active || s == "complete") {
        if (job.value("total_layers").toInt() > 0 && job.value("layer").toInt() > 0) head << QString("Layer %1 of %2").arg(job.value("layer").toInt()).arg(job.value("total_layers").toInt());
        if (active && job.value("time_left_s").toInt() > 0) head << "done around " + fmtClock(job.value("time_left_s").toInt());
        if (job.value("elapsed_s").toInt() > 0) head << fmtDur(job.value("elapsed_s").toInt()) + " elapsed";
    } else if (s == "offline") {
        head << "k2ctl is not answering: " + m_app->lastError();
    } else {
        head << "The printer is idle.";
    }
    m_headline->setText(head.join(QString::fromUtf8("  ·  ")));
    QStringList d;
    if (active) {
        if (job.value("file_progress").isDouble()) d << QString("file %1%").arg(job.value("file_progress").toDouble(), 0, 'f', 1);
        if (st.value("speed_pct").toInt() && st.value("speed_pct").toInt() != 100) d << QString("speed %1%").arg(st.value("speed_pct").toInt());
        if (st.value("flow_pct").toInt() && st.value("flow_pct").toInt() != 100) d << QString("flow %1%").arg(st.value("flow_pct").toInt());
        const QJsonObject cfs = st.value("cfs").toObject();
        if (!cfs.value("active").toString().isEmpty()) d << "feeding " + cfs.value("active").toString();
        if (!st.value("position").toString().isEmpty()) d << st.value("position").toString();
    }
    for (const QJsonValue &ev : st.value("errors").toArray()) d << (ev.isString() ? ev.toString() : QString("printer error"));
    m_detail->setText(d.join(QString::fromUtf8("  ·  ")));
    m_detail->setVisible(!d.isEmpty());
    const QJsonObject fans = st.value("fans").toObject();
    const QJsonObject rec = st.value("fan_ctrl").toObject().value("recommended").toObject();
    QString fl;
    if (!fans.isEmpty()) fl = QString::fromUtf8("FANS  part %1%  ·  aux %2%  ·  chamber %3%").arg(fans.value("part").toInt()).arg(fans.value("aux").toInt()).arg(fans.value("case").toInt());
    if (!rec.isEmpty()) fl += QString::fromUtf8("     RECOMMENDED  %1 / %2 / %3  (%4)").arg(rec.value("part").toInt()).arg(rec.value("aux").toInt()).arg(rec.value("chamber").toInt()).arg(rec.value("source").toString());
    m_fans->setText(fl);
    m_fans->setVisible(!fl.isEmpty());

    m_pause->setText(s == "paused" ? "Resume" : "Pause...");
    m_pause->setIcon(Symbols::icon(s == "paused" ? "play" : "pause", s == "paused" ? t.ok : t.warn));
    m_pause->setEnabled(active);
    m_cancel->setEnabled(active);
    m_light->setEnabled(m_app->online());
    m_light->blockSignals(true);
    m_light->setChecked(st.value("light").toBool());
    m_light->blockSignals(false);
    m_light->setIcon(Symbols::icon("lightbulb", st.value("light").toBool() ? t.gold : t.dim));
    m_recFans->setEnabled(m_app->online() && !rec.isEmpty());
    m_recFans->setIcon(Symbols::icon("fan", t.info));
    m_recFans->setToolTip(rec.isEmpty() ? QString() : QString("Apply part %1%, aux %2%, chamber %3% (%4)").arg(rec.value("part").toInt()).arg(rec.value("aux").toInt()).arg(rec.value("chamber").toInt()).arg(rec.value("source").toString()));

    // temperatures
    const QJsonObject temps = st.value("temps").toObject();
    for (TempTile *tile : m_tiles) {
        const QJsonObject o = temps.value(tile->key()).toObject();
        tile->setReading(o.value("actual").toDouble(), o.value("target").toDouble(), o.value("max").toDouble(), m_app->online() && temps.contains(tile->key()));
    }
    // cfs
    const QJsonObject cfs = st.value("cfs").toObject();
    QJsonObject unit;
    int loaded = 0, total = 0;
    for (const QJsonValue &bv : cfs.value("boxes").toArray()) {
        const QJsonObject b = bv.toObject();
        if (b.value("type").toInt() == 0 && unit.isEmpty()) unit = b;
        for (const QJsonValue &sv : b.value("slots").toArray()) {
            ++total;
            if (!sv.toObject().value("name").toString().isEmpty()) ++loaded;
        }
    }
    if (!m_app->online()) {
        m_cfsValue->setText("-");
        m_cfsSub->setText(QString());
    } else if (unit.isEmpty()) {
        m_cfsValue->setText(cfs.value("connected").toBool() ? "Connected" : "Not connected");
        m_cfsSub->setText(QString("%1 of %2 bays loaded").arg(loaded).arg(total));
    } else {
        m_cfsHead->setText(unit.value("name").toString("CFS"));
        m_cfsValue->setText(QString::fromUtf8("%1°  ·  %2% RH").arg(unit.value("temp").toDouble(), 0, 'f', 0).arg(unit.value("humidity").toDouble(), 0, 'f', 0));
        QString sub = QString("%1 of %2 bays loaded").arg(loaded).arg(total);
        if (!cfs.value("active").toString().isEmpty()) sub += QString::fromUtf8("  ·  feeding %1").arg(cfs.value("active").toString());
        m_cfsSub->setText(sub);
    }
    // printer
    const QJsonObject pr = st.value("printer").toObject();
    if (m_app->online()) {
        m_printerValue->setText(pr.value("name").toString(m_app->api()->baseUrl().host()));
        QStringList sub;
        sub << pr.value("model").toString();
        const QString ver = m_app->version().value("version").toString();
        if (!ver.isEmpty()) sub << "k2ctl " + ver;
        const QJsonObject src = st.value("sources").toObject();
        sub << QString("moonraker %1, device socket %2").arg(src.value("moonraker").toBool() ? "ok" : "down", src.value("cxws").toBool() ? "ok" : "down");
        m_printerSub->setText(sub.join(QString::fromUtf8("  ·  ")));
    } else {
        m_printerValue->setText(m_app->api()->configured() ? "Offline" : "Not set up");
        m_printerSub->setText(m_app->lastError());
    }
}
