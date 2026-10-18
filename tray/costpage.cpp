#include "costpage.h"

#include <QApplication>
#include <QDir>
#include <QDragEnterEvent>
#include <QDropEvent>
#include <QFile>
#include <QFileDialog>
#include <QFileInfo>
#include <QGridLayout>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QImage>
#include <QJsonArray>
#include <QJsonDocument>
#include <QLabel>
#include <QMimeData>
#include <QProcess>
#include <QPushButton>
#include <QRegularExpression>
#include <QScrollArea>
#include <QSettings>
#include <QStandardPaths>
#include <QTextBrowser>
#include <QTimer>
#include <QTreeWidget>
#include <QVBoxLayout>

#include "symbols.h"
#include "theme.h"
#include "tray.h"
#include "util.h"

// ---- CostPanel ---------------------------------------------------------------------------------

CostPanel::CostPanel(TrayApp *app, QWidget *parent) : QWidget(parent), m_app(app) {
    setAcceptDrops(true);
    const Viz::Theme t = Viz::Theme::current();
    auto *v = new QVBoxLayout(this);
    v->setContentsMargins(0, 0, 0, 0);
    v->setSpacing(10);
    auto *row = new QHBoxLayout;
    row->setSpacing(8);
    auto *pick = new QPushButton("Add Files...", this);
    pick->setIcon(Symbols::icon("plus", t.ink2));
    m_clear = new QPushButton("Clear", this);
    m_status = new QLabel("Pick a sliced .gcode or a Creality Print .3mf, or drop files here.", this);
    m_status->setObjectName("k2Muted");
    m_status->setWordWrap(true);
    row->addWidget(pick);
    row->addWidget(m_clear);
    row->addWidget(m_status, 1);
    v->addLayout(row);
    m_drop = new QLabel("Drop .gcode or .3mf files here", this);
    m_drop->setAlignment(Qt::AlignCenter);
    m_drop->setMinimumHeight(72);
    m_drop->setStyleSheet(QString("QLabel { color: %1; border: 1px dashed %2; border-radius: 9px; background: %3; }").arg(t.dim.name(), Viz::rgba(t.border2), t.deep.name()));
    v->addWidget(m_drop);
    m_view = new QTextBrowser(this);
    m_view->setOpenLinks(false);
    m_view->setMinimumHeight(200);
    m_view->setFrameShape(QFrame::NoFrame);
    m_view->setStyleSheet(QString("QTextBrowser { background: transparent; border: none; color: %1; }").arg(t.ink.name()));
    m_view->hide();
    v->addWidget(m_view, 1);
    connect(pick, &QPushButton::clicked, this, &CostPanel::browse);
    connect(m_clear, &QPushButton::clicked, this, [this] {
        m_items.clear();
        for (const QString &f : QDir(m_thumbs.path()).entryList({"thumb-*.png"})) QFile::remove(m_thumbs.filePath(f));
        render();
    });
}

void CostPanel::browse() {
    QSettings s("FalconTechnix", "K2ctl");
    const QString dir = s.value("cost_dir", QStandardPaths::writableLocation(QStandardPaths::HomeLocation)).toString();
    const QStringList files = QFileDialog::getOpenFileNames(window(), "Files to price", dir, "Sliced prints (*.gcode *.3mf);;G-code (*.gcode);;Creality Print projects (*.3mf);;All files (*)");
    if (files.isEmpty()) return;
    s.setValue("cost_dir", QFileInfo(files.first()).absolutePath());
    addFiles(files);
}

void CostPanel::dragEnterEvent(QDragEnterEvent *e) {
    if (e->mimeData()->hasUrls()) e->acceptProposedAction();
}

void CostPanel::dropEvent(QDropEvent *e) {
    QStringList paths;
    for (const QUrl &u : e->mimeData()->urls())
        if (u.isLocalFile()) paths << u.toLocalFile();
    addFiles(paths);
}

void CostPanel::addFiles(const QStringList &paths) {
    for (const QString &p : paths) {
        const QString ext = QFileInfo(p).suffix().toLower();
        if (ext == "gcode") estimateGcode(p, p, QFileInfo(p).fileName());
        else if (ext == "3mf") handle3mf(p);
        else m_items.append({p, QFileInfo(p).fileName(), {}, "not a .gcode or .3mf; slice it in Creality Print first"});
    }
    render();
}

void CostPanel::setBusy(const QString &msg) {
    m_status->setText(m_pending > 0 ? msg : QString("%1 file%2 priced.").arg(m_items.size()).arg(m_items.size() == 1 ? "" : "s"));
}

// A .3mf saved after slicing carries Metadata/plate_N.gcode; use those. Otherwise slice it
// headless (no display, so it cannot touch an open Creality Print window).
void CostPanel::handle3mf(const QString &path) {
    const QString name = QFileInfo(path).fileName();
    auto *tmp = new QTemporaryDir;
    m_tmp << tmp;
    QProcess list;
    list.start("unzip", {"-Z1", path});
    list.waitForFinished(15000);
    QStringList plates;
    for (const QString &l : QString::fromUtf8(list.readAllStandardOutput()).split('\n'))
        if (QRegularExpression("^Metadata/plate_\\d+\\.gcode$").match(l.trimmed()).hasMatch()) plates << l.trimmed();
    if (!plates.isEmpty()) {
        for (const QString &pl : plates) {
            const QString out = tmp->filePath(QFileInfo(pl).fileName());
            QProcess x;
            x.setStandardOutputFile(out);
            x.start("unzip", {"-p", path, pl});
            x.waitForFinished(60000);
            estimateGcode(out, path, QString("%1, %2").arg(name, QFileInfo(pl).baseName().replace('_', ' ')));
        }
        return;
    }
    const QString slicer = m_app->settings().slicer;
    if (!QFileInfo(slicer).isExecutable()) {
        m_items.append({path, name, {}, "this project is not sliced and Creality Print was not found at " + slicer + " (Settings sets the path)"});
        return;
    }
    auto *p = new QProcess(this);
    QProcessEnvironment env = QProcessEnvironment::systemEnvironment();
    env.remove("DISPLAY");
    env.remove("WAYLAND_DISPLAY");
    p->setProcessEnvironment(env);
    ++m_pending;
    setBusy("Slicing " + name + "...");
    // The Creality Print command line crashes or hangs on multicolour projects; give up after
    // two minutes rather than leave a slicer running.
    auto *limit = new QTimer(p);
    limit->setSingleShot(true);
    connect(limit, &QTimer::timeout, p, [p] { p->kill(); });
    limit->start(120000);
    connect(p, &QProcess::finished, this, [this, p, tmp, path, name](int code, QProcess::ExitStatus st) {
        p->deleteLater();
        --m_pending;
        QDir d(tmp->path());
        const QStringList gs = d.entryList({"plate_*.gcode"}, QDir::Files, QDir::Name);
        if (gs.isEmpty()) {
            m_items.append({path, name, {}, st == QProcess::CrashExit || code != 0
                                                 ? QString("Creality Print could not slice this headless (exit %1). Its command line fails on multicolour projects; "
                                                           "slice it in Creality Print, export the plate gcode, and pick that file.").arg(code)
                                                 : QString("slicing produced no gcode")});
            render();
            return;
        }
        for (const QString &g : gs) estimateGcode(d.filePath(g), path, gs.size() > 1 ? QString("%1, %2").arg(name, QFileInfo(g).baseName().replace('_', ' ')) : name);
    });
    p->start(slicer, {"--slice", "0", "--outputdir", tmp->path(), path});
}

// Sends the first 600 kB and last 80 kB (thumbnail, filament and time lines) to k2ctl.
void CostPanel::estimateGcode(const QString &gcodePath, const QString &source, const QString &label) {
    QFile f(gcodePath);
    if (!f.open(QIODevice::ReadOnly)) {
        m_items.append({source, label, {}, f.errorString()});
        return;
    }
    const qint64 n = f.size();
    const QByteArray head = f.read(600000);
    QByteArray tail;
    if (n > 600000) {
        f.seek(qMax<qint64>(600000, n - 80000));
        tail = f.readAll();
    }
    if (!m_app->api()->configured()) {
        m_items.append({source, label, {}, "no backend URL; set it in Settings"});
        return;
    }
    const QJsonObject body{{"name", QFileInfo(label).fileName()}, {"head", QString::fromUtf8(head)}, {"tail", QString::fromUtf8(tail)}};
    ++m_pending;
    setBusy("Pricing " + label + "...");
    const int idx = m_items.size();
    m_items.append({source, label, {}, {}});
    m_app->api()->post("/api/costs/estimate", body, [this, idx](const QJsonValue &v, const QString &err, int) {
        --m_pending;
        if (idx < m_items.size()) {
            if (!err.isEmpty()) m_items[idx].error = err;
            else {
                QJsonObject est = v.toObject();
                // A headless slice renders no thumbnail; the project keeps its own plate preview.
                const QString src = m_items[idx].source;
                if (est.value("thumb").toString().isEmpty() && src.endsWith(".3mf", Qt::CaseInsensitive)) {
                    const QRegularExpressionMatch m = QRegularExpression("plate (\\d+)$").match(m_items[idx].label);
                    QProcess x;
                    x.start("unzip", {"-p", src, QString("Metadata/plate_%1.png").arg(m.hasMatch() ? m.captured(1) : "1")});
                    x.waitForFinished(15000);
                    const QByteArray png = x.readAllStandardOutput();
                    if (png.startsWith("\x89PNG")) est["thumb"] = QString::fromLatin1(png.toBase64());
                }
                m_items[idx].est = est;
            }
        }
        render();
        if (m_pending == 0) emit settled();
    }, this, 60000);
}

void CostPanel::render() {
    const Viz::Theme t = Viz::Theme::current();
    setBusy(m_status->text());
    m_view->setVisible(!m_items.isEmpty());
    m_drop->setVisible(m_items.isEmpty());
    const QString css = QString("<style>body{color:%1;} td{padding:2px 8px 2px 0;} .big{font-size:20pt;font-weight:bold;color:%1;} .dim{color:%2;} .err{color:%3;} hr{border:0;border-top:1px solid %4;} b{color:%1;}</style>")
                            .arg(t.ink.name(), t.muted.name(), t.fail.name(), t.grid.name());
    QString html;
    double tc = 0, tf = 0, te = 0, tg = 0, ts = 0;
    QString cur = m_app->ledger().value("settings").toObject().value("currency").toString("$");
    int ok = 0;
    for (int i = 0; i < m_items.size(); ++i) {
        const Item &it = m_items[i];
        html += "<hr>";
        if (!it.error.isEmpty()) {
            html += QString("<p><b>%1</b><br><span class='err'>%2</span></p>").arg(it.label.toHtmlEscaped(), it.error.toHtmlEscaped());
            continue;
        }
        if (it.est.isEmpty()) {
            html += QString("<p><b>%1</b><br><span class='dim'>working...</span></p>").arg(it.label.toHtmlEscaped());
            continue;
        }
        const QJsonObject &e = it.est;
        cur = e.value("currency").toString(cur);
        const QString thumb = e.value("thumb").toString();
        QString img;
        if (!thumb.isEmpty() && m_thumbs.isValid()) {
            const QString f = m_thumbs.filePath(QString("thumb-%1.png").arg(i));
            if (!QFileInfo::exists(f)) QImage::fromData(QByteArray::fromBase64(thumb.toLatin1())).scaled(150, 150, Qt::KeepAspectRatio, Qt::SmoothTransformation).save(f);
            img = QString("<img src='%1' width='150' height='150'>").arg(QUrl::fromLocalFile(f).toString());
        }
        QString mats;
        for (const QJsonValue &mv : e.value("materials").toArray()) {
            const QJsonObject m = mv.toObject();
            QString col = m.value("color").toString();
            if (col.isEmpty()) col = "#888888";
            const QString dot = QColor(col).lightnessF() > 0.85 && !t.dark ? "<span style='color:#888888'>&#9675;</span>" : QString("<span style='color:%1'>&#9679;</span>").arg(col);
            mats += QString("<tr><td>%1 %2</td><td>%3</td><td class='dim'>at %4/kg</td><td>%5</td></tr>")
                        .arg(dot, m.value("type").toString().toHtmlEscaped(), grams(m.value("g").toDouble()), money(m.value("price_kg").toDouble(), cur), money(m.value("cost").toDouble(), cur));
        }
        QString warn;
        for (const QJsonValue &w : e.value("warnings").toArray()) warn += "<br><span class='err'>" + w.toString().toHtmlEscaped() + "</span>";
        html += QString("<table><tr><td valign='top'>%1</td><td valign='top'>"
                        "<b>%2</b><br><span class='big'>%3</span><br>"
                        "filament %4 (%5) &nbsp; electricity %6 (%7 kWh)<br>"
                        "<span class='dim'>about %8 on the printer (slicer says %9; this K2 runs %10 of that over %11 jobs) · nozzle %12° bed %13°</span>"
                        "<table>%14</table>%15</td></tr></table>")
                    .arg(img, it.label.toHtmlEscaped(), money(e.value("cost").toDouble(), cur), money(e.value("filament_cost").toDouble(), cur), grams(e.value("g").toDouble()),
                         money(e.value("energy_cost").toDouble(), cur), QString::number(e.value("kwh").toDouble(), 'f', 2), fmtHm(e.value("total_s").toDouble()), fmtHm(e.value("slicer_s").toDouble()),
                         QString::number(e.value("time_factor").toDouble() * 100, 'f', 0) + "%", QString::number(e.value("factor_jobs").toInt()), QString::number(e.value("nozzle_c").toDouble(), 'f', 0),
                         QString::number(e.value("bed_c").toDouble(), 'f', 0), mats, warn);
        tc += e.value("cost").toDouble();
        tf += e.value("filament_cost").toDouble();
        te += e.value("energy_cost").toDouble();
        tg += e.value("g").toDouble();
        ts += e.value("total_s").toDouble();
        ++ok;
    }
    QString top;
    if (ok > 1)
        top = QString("<p><span class='big'>%1</span> for %2 prints<br>filament %3 (%4) &nbsp; electricity %5 &nbsp; about %6 on the printer</p>")
                  .arg(money(tc, cur)).arg(ok).arg(money(tf, cur), grams(tg), money(te, cur), fmtHm(ts));
    m_view->setHtml(css + top + html);
}

// ---- CostPage ----------------------------------------------------------------------------------

static QFrame *statTile(QWidget *parent, const QString &header, QLabel **value, QLabel **sub) {
    auto *f = new QFrame(parent);
    f->setObjectName("k2Tile");
    auto *l = new QVBoxLayout(f);
    l->setContentsMargins(14, 12, 14, 12);
    l->setSpacing(3);
    l->addWidget(new Viz::MicroHeader(header, f));
    *value = new QLabel("-", f);
    (*value)->setFont(Viz::monoFont(22, true));
    *sub = new QLabel(f);
    (*sub)->setObjectName("k2Muted");
    l->addWidget(*value);
    l->addWidget(*sub);
    return f;
}

CostPage::CostPage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("Costs");
    setAcceptDrops(true);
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

    auto *tiles = new QGridLayout;
    tiles->setSpacing(10);
    static const char *names[5] = {"Prints", "Filament", "Electricity", "Cost in all", "Printer time"};
    for (int i = 0; i < 5; ++i) {
        tiles->addWidget(statTile(page, names[i], &m_tileValue[i], &m_tileSub[i]), 0, i);
        tiles->setColumnStretch(i, 1);
    }
    lay->addLayout(tiles);

    auto *ledger = Viz::card(page);
    auto *ll = new QVBoxLayout(ledger);
    ll->setContentsMargins(16, 14, 16, 16);
    ll->setSpacing(10);
    ll->addWidget(new Viz::MicroHeader("Ledger", ledger, "every print k2ctl has seen, newest first"));
    m_table = new QTreeWidget(ledger);
    m_table->setHeaderLabels({"", "Print", "Started", "Took", "Filament", "Energy", "Cost", "State"});
    m_table->setRootIsDecorated(false);
    m_table->setAlternatingRowColors(true);
    m_table->setIconSize(QSize(36, 36));
    m_table->setUniformRowHeights(true);
    m_table->header()->setSectionResizeMode(1, QHeaderView::Stretch);
    m_table->header()->setStretchLastSection(false);
    m_table->setMinimumHeight(360);
    ll->addWidget(m_table);
    m_note = Viz::mutedLabel(QString(), ledger);
    ll->addWidget(m_note);
    lay->addWidget(ledger);

    auto *est = Viz::card(page);
    auto *el = new QVBoxLayout(est);
    el->setContentsMargins(16, 14, 16, 16);
    el->setSpacing(10);
    el->addWidget(new Viz::MicroHeader("Estimate before printing", est, "POST /api/costs/estimate"));
    m_estimator = new CostPanel(app, est);
    el->addWidget(m_estimator);
    lay->addWidget(est);
    lay->addStretch(1);

    connect(app, &TrayApp::ledgerUpdated, this, &CostPage::applyLedger);
    connect(m_estimator, &CostPanel::settled, this, [this] { m_app->pollLedger(); });
    applyLedger();
}

void CostPage::setActive(bool on) {
    Page::setActive(on);
    if (on) m_app->pollLedger();
}

void CostPage::refresh() { m_app->pollLedger(); }

void CostPage::dragEnterEvent(QDragEnterEvent *e) {
    if (e->mimeData()->hasUrls()) e->acceptProposedAction();
}

void CostPage::dropEvent(QDropEvent *e) {
    QStringList paths;
    for (const QUrl &u : e->mimeData()->urls())
        if (u.isLocalFile()) paths << u.toLocalFile();
    m_estimator->addFiles(paths);
}

void CostPage::fetchThumb(const QString &id) {
    if (m_thumbs.contains(id) || m_thumbWanted.contains(id)) return;
    m_thumbWanted.insert(id);
    m_app->api()->getBytes("/api/jobs/" + id + "/thumb", [this, id](const QByteArray &data, const QString &, const QString &err, int) {
        if (!err.isEmpty()) return;
        QPixmap pm;
        if (!pm.loadFromData(data)) return;
        m_thumbs[id] = pm.scaled(72, 72, Qt::KeepAspectRatio, Qt::SmoothTransformation);
        for (int i = 0; i < m_table->topLevelItemCount(); ++i)
            if (m_table->topLevelItem(i)->data(0, Qt::UserRole).toString() == id) m_table->topLevelItem(i)->setIcon(0, QIcon(m_thumbs[id]));
    }, this);
}

void CostPage::applyLedger() {
    const Viz::Theme t = Viz::Theme::current();
    const QJsonObject led = m_app->ledger();
    const QJsonObject totals = led.value("totals").toObject();
    const QJsonObject settings = led.value("settings").toObject();
    const QString cur = settings.value("currency").toString("$");
    if (led.isEmpty()) {
        m_note->setText(m_app->online() ? "The ledger has not loaded yet." : "Offline: " + m_app->lastError());
        return;
    }
    m_tileValue[0]->setText(QString::number(totals.value("jobs").toInt()));
    m_tileSub[0]->setText("in the ledger");
    m_tileValue[1]->setText(grams(totals.value("g").toDouble()));
    m_tileSub[1]->setText(money(totals.value("filament_cost").toDouble(), cur));
    m_tileValue[2]->setText(QString::number(totals.value("kwh").toDouble(), 'f', 1) + " kWh");
    m_tileSub[2]->setText(money(totals.value("energy_cost").toDouble(), cur) + QString(" at %1/kWh").arg(money(settings.value("kwh_price").toDouble(), cur)));
    m_tileValue[3]->setText(money(totals.value("cost").toDouble(), cur));
    m_tileSub[3]->setText("filament and electricity");
    m_tileValue[4]->setText(QString::number(totals.value("hours").toDouble(), 'f', 1) + " h");
    m_tileSub[4]->setText("printing");

    const QString cur0 = m_table->currentItem() ? m_table->currentItem()->data(0, Qt::UserRole).toString() : QString();
    m_table->clear();
    int row = 0;
    for (const QJsonValue &jv : led.value("jobs").toArray()) {
        const QJsonObject j = jv.toObject();
        const QString id = j.value("id").toString();
        QStringList mats;
        for (const QJsonValue &mv : j.value("materials").toArray()) mats << mv.toObject().value("type").toString();
        mats.removeDuplicates();
        QString status = j.value("status").toString();
        status.replace('_', ' ');
        auto *it = new QTreeWidgetItem(m_table, {QString(), j.value("title").toString(j.value("file").toString()), fmtWhen(j.value("start").toDouble()), fmtHm(j.value("total_s").toDouble()),
                                                 grams(j.value("g").toDouble()) + (mats.isEmpty() ? QString() : " " + mats.join("/")), QString::number(j.value("kwh").toDouble(), 'f', 2) + " kWh",
                                                 money(j.value("cost").toDouble(), cur), status});
        it->setData(0, Qt::UserRole, id);
        it->setToolTip(1, j.value("file").toString());
        for (int c = 2; c < 8; ++c) it->setTextAlignment(c, c == 7 ? Qt::AlignLeft | Qt::AlignVCenter : Qt::AlignRight | Qt::AlignVCenter);
        it->setFont(6, Viz::monoFont(12, true));
        const QColor sc = status == "completed" ? t.ok : status == "in progress" ? t.accent : status.contains("cancel") ? t.warn : status.contains("error") || status.contains("fail") ? t.fail : t.muted;
        it->setForeground(7, sc);
        if (m_thumbs.contains(id)) it->setIcon(0, QIcon(m_thumbs[id]));
        else if (j.value("thumb").toBool() && row < 120) fetchThumb(id);
        if (id == cur0) m_table->setCurrentItem(it);
        ++row;
    }
    m_table->setColumnWidth(0, 48);
    for (int c = 2; c < 8; ++c) m_table->resizeColumnToContents(c);
    m_note->setText(QString("Prices: %1 default per kg, %2 per kWh, hotend %3 W, bed %4 W, base %5 W. Set them with Prices in the dashboard's print library.")
                        .arg(money(settings.value("default_kg").toDouble(), cur), money(settings.value("kwh_price").toDouble(), cur))
                        .arg(settings.value("hotend_w").toInt()).arg(settings.value("bed_w").toInt()).arg(settings.value("base_w").toInt()));
}

// ---- CostWindow --------------------------------------------------------------------------------

CostWindow::CostWindow(TrayApp *app, QWidget *parent) : QWidget(parent) {
    setWindowTitle("K2ctl: Print Cost");
    setObjectName("k2Page");
    resize(680, 720);
    auto *lay = new QVBoxLayout(this);
    lay->setContentsMargins(20, 16, 20, 16);
    lay->setSpacing(10);
    lay->addWidget(new Viz::MicroHeader("Estimate before printing", this));
    m_panel = new CostPanel(app, this);
    lay->addWidget(m_panel, 1);
    // K2CTL_COST_GRAB=file.png saves the window once everything is priced (README screenshots).
    connect(m_panel, &CostPanel::settled, this, [this] {
        const QString grabTo = qEnvironmentVariable("K2CTL_COST_GRAB");
        if (!grabTo.isEmpty()) QTimer::singleShot(800, this, [this, grabTo] {
            grab().save(grabTo);
            qApp->quit();
        });
    });
}
