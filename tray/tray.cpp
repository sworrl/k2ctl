#include "tray.h"

#include <QApplication>
#include <QColorDialog>
#include <QDateTime>
#include <QDesktopServices>
#include <QInputDialog>
#include <QJsonDocument>
#include <QMessageBox>
#include <QPushButton>
#include <QRegularExpression>
#include <QStyleHints>
#include <cmath>

#include "appicon.h"
#include "costpage.h"
#include "mainwindow.h"
#include "symbols.h"
#include "theme.h"
#include "util.h"

TrayApp::TrayApp(QObject *parent) : QObject(parent) {
    applySettings(AppSettings::load());
    m_tray.setContextMenu(&m_menu);
#ifdef Q_OS_MACOS
    m_tray.setIcon(Symbols::menuBarIcon(Symbols::Bar()));
#else
    m_tray.setIcon(AppIcon::icon(AppIcon::State::Offline));
#endif
    m_tray.setToolTip("K2ctl: connecting");
    m_tray.show();

    connect(&m_tray, &QSystemTrayIcon::activated, this, [this](QSystemTrayIcon::ActivationReason r) {
#ifndef Q_OS_MACOS
        if (r == QSystemTrayIcon::Trigger || r == QSystemTrayIcon::DoubleClick) openMain();
        else if (r == QSystemTrayIcon::MiddleClick) openMain("sensors");
#else
        (void)r;
#endif
    });
    connect(&m_menu, &QMenu::aboutToShow, this, &TrayApp::rebuildMenu);
    m_iconAnim.setInterval(100);
    connect(&m_iconAnim, &QTimer::timeout, this, [this] {
        m_phase = std::fmod(m_phase + 0.04, 1.0);
        updateIcon();
    });
    connect(&m_poll, &QTimer::timeout, this, &TrayApp::poll);
    m_poll.start(m_settings.pollMs);
    rebuildMenu();
    poll();
    if (!m_settings.ready()) QTimer::singleShot(500, this, &TrayApp::openSettings);
}

void TrayApp::applySettings(const AppSettings &s) {
    m_settings = s;
    m_api.configure(s.server);
    m_poll.setInterval(qMax(500, s.pollMs));
    m_tick = 0;
}

QJsonObject TrayApp::profile(const QString &id) const {
    for (const QJsonValue &v : m_profiles)
        if (v.toObject().value("id").toString() == id) return v.toObject();
    return {};
}

QString TrayApp::state() const { return m_online ? jobState(m_status) : QString("offline"); }

QString TrayApp::look() const { return m_online ? stageGroup(m_status) : QString("offline"); }

QString TrayApp::stageText() const { return m_online ? stageLine(m_status) : QString("Offline"); }

QString TrayApp::printerName() const {
    const QString n = m_status.value("printer").toObject().value("name").toString();
    return n.isEmpty() ? QString("K2") : n;
}

// ---- polling ---------------------------------------------------------------------------------

void TrayApp::poll() {
    if (!m_api.configured()) {
        m_online = false;
        m_lastError = "no backend URL";
        updateIcon();
        return;
    }
    m_api.get("/api/status", [this](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty()) {
            const bool changed = m_online || m_lastError != err;
            m_online = false;
            m_lastError = err;
            if (changed) {
                emit connectionChanged(false, err);
                emit statusUpdated(m_status);
            }
            updateIcon();
            return;
        }
        const bool wasOffline = !m_online;
        m_online = true;
        m_lastError.clear();
        if (wasOffline) emit connectionChanged(true, {});
        applyStatus(v.toObject());
    }, this);
    // the slower things, staggered over the ticks
    const int t = m_tick++;
    if (t % 30 == 1 || m_profiles.isEmpty() && t % 5 == 1) pollProfiles();
    if (t % 15 == 2 || m_ledger.isEmpty() && t % 5 == 2) pollLedger();
    if (t % 60 == 3 || m_version.isEmpty() && t % 5 == 3) {
        m_api.get("/api/version", [this](const QJsonValue &v, const QString &err, int) {
            if (err.isEmpty()) {
                m_version = v.toObject();
                emit versionUpdated();
            }
        }, this);
    }
}

void TrayApp::pollProfiles() {
    m_api.get("/api/profiles", [this](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty() || !v.isArray()) return;
        m_profiles = v.toArray();
        emit profilesUpdated(m_profiles);
    }, this);
}

void TrayApp::pollLedger() {
    m_api.get("/api/jobs", [this](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty()) return;
        m_ledger = v.toObject();
        emit ledgerUpdated(m_ledger);
    }, this);
}

// Notifications follow the job's state word: standby/complete -> printing is a start, printing or
// paused -> complete, cancelled or error is an end. The first poll only primes the memory.
void TrayApp::applyStatus(const QJsonObject &st) {
    m_status = st;
    const QJsonObject job = jobOf(st);
    const QString s = jobState(st), file = jobTitle(job);
    if (m_primed && s != m_prevState) {
        const QString name = file.isEmpty() ? m_prevFile : file;
        if (s == "printing" && !isActiveJob(m_prevState)) notify("Print started", name.isEmpty() ? QString("The K2 is printing.") : name);
        else if (s == "complete" && isActiveJob(m_prevState)) notify("Print finished", QString("%1 is done after %2.").arg(name, fmtDur(job.value("elapsed_s").toInt())));
        else if (s == "error") notify("Printer error", name.isEmpty() ? QString("The K2 reports an error.") : name + " stopped with an error.", QSystemTrayIcon::Critical);
        else if (s == "cancelled" && isActiveJob(m_prevState)) notify("Print cancelled", name);
        else if (s == "paused" && m_prevState == "printing") notify("Print paused", name + " is paused. It does not resume on its own.", QSystemTrayIcon::Warning);
    }
    for (const QJsonValue &ev : st.value("errors").toArray()) {
        const QString e = ev.isString() ? ev.toString() : QJsonDocument(ev.toObject()).toJson(QJsonDocument::Compact);
        if (m_primed && !m_errorsSeen.contains(e)) notify("Printer fault", e.left(200), QSystemTrayIcon::Critical);
        m_errorsSeen.insert(e);
    }
    if (st.value("errors").toArray().isEmpty()) m_errorsSeen.clear();
    // the stage: Klipper going down, and a k2core routine that waits for an answer
    const QJsonObject stg = stageOf(st);
    const QString key = stg.value("key").toString();
    if (m_primed && key != m_prevStageKey) {
        if (key == "klipper_shutdown" || key == "klipper_error" || key == "klipper_disconnected")
            notify(stg.value("text").toString(), stg.value("detail").toString().isEmpty() ? QString("The printer's firmware stopped.") : stg.value("detail").toString().left(200),
                   QSystemTrayIcon::Critical);
        else if (key == "unclog_prompt") notify("Heat & unclog needs you", stg.value("detail").toString().left(200), QSystemTrayIcon::Warning);
    }
    m_prevStageKey = key;
    m_prevState = s;
    if (!file.isEmpty()) m_prevFile = file;
    m_primed = true;
    updateIcon();
    emit statusUpdated(m_status);
}

QString TrayApp::summary() const {
    if (!m_online) return "offline: " + m_lastError;
    const QJsonObject job = jobOf(m_status);
    const QJsonObject temps = m_status.value("temps").toObject();
    const QJsonObject stg = stageOf(m_status);
    auto tt = [&](const QString &k) {
        const QJsonObject o = temps.value(k).toObject();
        return QString::fromUtf8("%1/%2°").arg(o.value("actual").toDouble(), 0, 'f', 0).arg(o.value("target").toDouble(), 0, 'f', 0);
    };
    const QString s = jobState(m_status);
    QStringList parts;
    parts << stageLine(m_status);
    if (stg.isEmpty() && isActiveJob(s)) {
        const double p = jobProgress(job);
        if (p >= 0) parts.last() += QString(" %1%").arg(int(p * 100));
    }
    if (!stg.value("detail").toString().isEmpty()) parts << stg.value("detail").toString();
    if (isActiveJob(s)) {
        if (!jobTitle(job).isEmpty()) parts << jobTitle(job);
        if (job.value("time_left_s").toInt() > 0 && !stg.value("setup").toBool())
            parts << fmtDur(job.value("time_left_s").toInt()) + " left, done " + fmtClock(job.value("time_left_s").toInt());
    }
    parts << "nozzle " + tt("nozzle") << "bed " + tt("bed");
    if (temps.contains("chamber")) parts << "chamber " + tt("chamber");
    if (stg.value("light").toBool()) parts << "light on";
    if (stg.value("faults").toInt() > 0 && stageGroup(m_status) != "fault") parts << "fault: " + stg.value("fault").toString();
    return parts.join(QString::fromUtf8("  ·  "));
}

// The menu bar item draws the stage group (Symbols::Bar), with the exact stage as its badge.
Symbols::Bar TrayApp::bar() const {
    Symbols::Bar b;
    b.look = look();
    if (!m_online) return b;
    const QJsonObject stg = stageOf(m_status);
    b.glyph = stageGlyph(stg.value("key").toString());
    if (b.look == "printing") b.progress = jobProgress(jobOf(m_status));
    else if (stg.contains("progress") && stg.value("progress").toDouble(-1) >= 0 &&
             (b.look == "heating" || b.look == "setup" || b.look == "busy"))
        b.progress = stg.value("progress").toDouble();
    b.attention = b.look != "fault" && (!m_status.value("errors").toArray().isEmpty() || stg.value("faults").toInt() > 0);
    b.hot = stg.value("hot").toBool();
    b.light = stg.contains("light") ? stg.value("light").toBool() : m_status.value("light").toBool();
    return b;
}

void TrayApp::updateIcon() {
    const Symbols::Bar b = bar();
#ifdef Q_OS_MACOS
    const bool mono = m_settings.monochromeIcon;
#else
    const bool mono = false;
#endif
    // animate only while something runs, in colour: a few frames a second, nothing when idle
    const bool animate = Symbols::barAnimates(b) && !mono;
    if (animate && !m_iconAnim.isActive()) m_iconAnim.start();
    if (!animate && m_iconAnim.isActive()) m_iconAnim.stop();
    // the bar follows the system appearance, not the app's theme
    bool darkBar = Viz::Theme::current().dark;
    if (auto *h = QGuiApplication::styleHints()) {
        if (h->colorScheme() == Qt::ColorScheme::Dark) darkBar = true;
        else if (h->colorScheme() == Qt::ColorScheme::Light) darkBar = false;
    }
    // redraw only when what the icon shows changed (progress in 1 % steps, the phase while animating)
    const QString key = QString("%1|%2|%3|%4|%5%6%7|%8|%9")
                            .arg(mono)
                            .arg(b.look, b.glyph)
                            .arg(b.progress < 0 ? -1 : int(b.progress * 100))
                            .arg(b.attention)
                            .arg(b.hot)
                            .arg(b.light)
                            .arg(animate ? int(m_phase * 100) : 0)
                            .arg(darkBar);
    if (key != m_iconKey) {
        m_iconKey = key;
#ifdef Q_OS_MACOS
        if (mono) m_tray.setIcon(Symbols::menuBarIcon(b)); // a template image, tinted by the system
        else m_tray.setIcon(Symbols::menuBarColorIcon(b, m_phase, darkBar));
#else
        using S = AppIcon::State;
        static const QHash<QString, S> states{{"offline", S::Offline}, {"printing", S::Printing}, {"paused", S::Paused}, {"pausing", S::Paused},
                                              {"error", S::Error}, {"klipper", S::Error}, {"cancelled", S::Error}, {"cancelling", S::Error},
                                              {"fault", S::Error}, {"complete", S::Complete}, {"heating", S::Heating}, {"cooling", S::Heating},
                                              {"setup", S::Setup}, {"resuming", S::Setup}, {"busy", S::Busy}};
        m_tray.setIcon(AppIcon::icon(states.value(b.look, S::Idle), b.progress, b.attention));
#endif
    }
    m_tray.setToolTip("K2ctl: " + summary());
}

// ---- the menu --------------------------------------------------------------------------------

void TrayApp::rebuildMenu() {
    m_menu.clear();
    const Viz::Theme t = Viz::Theme::current();
    const QJsonObject job = jobOf(m_status);
    const QString s = state();
    const QString lk = look();
    const QJsonObject stg = stageOf(m_status);
    QAction *title = m_menu.addAction(QString("%1: %2").arg(printerName(), stageText()));
    title->setEnabled(false);
    QFont bold = title->font();
    bold.setBold(true);
    title->setFont(bold);
    static const QHash<QString, QString> headIcons{{"printing", "nozzle"}, {"setup", "nozzle"}, {"heating", "thermometer"}, {"cooling", "thermometer"},
                                                   {"busy", "gearshape"}, {"paused", "pause"}, {"pausing", "pause"}, {"resuming", "play"},
                                                   {"cancelling", "stop"}, {"cancelled", "stop"}, {"complete", "checkmark.circle"}, {"error", "exclamationmark.triangle"},
                                                   {"offline", "exclamationmark.triangle"}, {"klipper", "exclamationmark.triangle"}, {"fault", "exclamationmark.triangle"}};
    QString headIcon = headIcons.value(lk, "printer");
    if (stg.value("key").toString().startsWith("cfs_")) headIcon = "cfs";
    title->setIcon(Symbols::icon(headIcon, t.stateColor(lk)));
    if (m_online && !stg.value("detail").toString().isEmpty()) m_menu.addAction("      " + stg.value("detail").toString().left(90))->setEnabled(false);
    if (m_online) {
        if (isActiveJob(s) || s == "complete") {
            QStringList l1;
            if (!jobTitle(job).isEmpty()) l1 << jobTitle(job);
            const double p = jobProgress(job);
            if (p >= 0 && isActiveJob(s)) l1 << QString("%1%").arg(p * 100, 0, 'f', 1);
            if (job.value("total_layers").toInt() > 0 && job.value("layer").toInt() > 0) l1 << QString("layer %1/%2").arg(job.value("layer").toInt()).arg(job.value("total_layers").toInt());
            m_menu.addAction(l1.join(QString::fromUtf8("  ·  ")))->setEnabled(false);
            if (isActiveJob(s)) {
                QStringList l2;
                l2 << fmtDur(job.value("time_left_s").toInt()) + " left" << "done around " + fmtClock(job.value("time_left_s").toInt()) << fmtDur(job.value("elapsed_s").toInt()) + " elapsed";
                m_menu.addAction("      " + l2.join(QString::fromUtf8("  ·  ")))->setEnabled(false);
            }
        }
        const QJsonObject temps = m_status.value("temps").toObject();
        auto tt = [&](const QString &k) {
            const QJsonObject o = temps.value(k).toObject();
            return QString::fromUtf8("%1/%2°").arg(o.value("actual").toDouble(), 0, 'f', 0).arg(o.value("target").toDouble(), 0, 'f', 0);
        };
        QString tl = "nozzle " + tt("nozzle") + "  ·  bed " + tt("bed");
        if (temps.contains("chamber")) tl += QString::fromUtf8("  ·  chamber %1°").arg(temps.value("chamber").toObject().value("actual").toDouble(), 0, 'f', 0);
        m_menu.addAction(Symbols::icon("thermometer", t.nozzle), tl)->setEnabled(false);
        const QJsonObject fans = m_status.value("fans").toObject();
        m_menu.addAction(Symbols::icon("fan", t.info), QString("fans part %1%  ·  aux %2%  ·  chamber %3%").arg(fans.value("part").toInt()).arg(fans.value("aux").toInt()).arg(fans.value("case").toInt()))->setEnabled(false);
        for (const QJsonValue &ev : m_status.value("errors").toArray()) {
            QAction *e = m_menu.addAction(Symbols::icon("exclamationmark.triangle", t.fail), (ev.isString() ? ev.toString() : QString("printer error")).left(90));
            e->setEnabled(false);
        }
    } else {
        QAction *e = m_menu.addAction("    " + m_lastError.left(90));
        e->setEnabled(false);
    }
    for (QAction *a : m_menu.actions()) a->setIconVisibleInMenu(!a->icon().isNull());
    m_menu.addSeparator();

    QMenu *fil = m_menu.addMenu(Symbols::icon("cfs", t.ink2), "Filament Slots");
    fil->menuAction()->setIconVisibleInMenu(true);
    buildFilamentMenu(fil);
    m_menu.addSeparator();

    if (s == "printing") {
        m_menu.addAction(Symbols::icon("pause", t.warn), "Pause Print...", this, [this] { pausePrint(nullptr); })->setIconVisibleInMenu(true);
    } else {
        QAction *res = m_menu.addAction(Symbols::icon("play", t.ok), "Resume Print", this, [this] { resumePrint(nullptr); });
        res->setEnabled(s == "paused");
        res->setIconVisibleInMenu(true);
    }
    QAction *cancel = m_menu.addAction(Symbols::icon("stop", t.fail), "Cancel Print...", this, [this] { cancelPrint(nullptr); });
    cancel->setEnabled(isActiveJob(s));
    cancel->setIconVisibleInMenu(true);
    const int lightOff = stg.value("light_off_s").toInt();
    QAction *light = m_menu.addAction(Symbols::icon("lightbulb", t.gold), lightOff > 0 ? QString("Chamber Light (off in %1)").arg(fmtDur(lightOff)) : QString("Chamber Light"));
    light->setCheckable(true);
    light->setChecked(m_status.value("light").toBool());
    light->setEnabled(m_online);
    light->setIconVisibleInMenu(true);
    connect(light, &QAction::triggered, this, [this](bool on) { setLight(on); });
    QMenu *fans = m_menu.addMenu(Symbols::icon("fan", t.info), "Fans");
    fans->menuAction()->setIconVisibleInMenu(true);
    fans->setEnabled(m_online);
    buildFansMenu(fans);
    m_menu.addSeparator();

    m_menu.addAction("Open K2ctl", this, [this] { openMain(); });
    m_menu.addAction("Model...", this, [this] { openMain("model"); });
    m_menu.addAction("Timelapse...", this, [this] { openMain("timelapse"); });
    m_menu.addAction("Camera...", this, [this] { openMain("camera"); });
    m_menu.addAction("Sensors...", this, [this] { openMain("sensors"); });
    m_menu.addAction("Estimate Print Cost...", this, [this] { openMain("costs"); });
    m_menu.addAction("Open Dashboard in Browser", this, &TrayApp::openDashboard);
    m_menu.addSeparator();
    QAction *settings = m_menu.addAction("Settings...", this, &TrayApp::openSettings);
    settings->setShortcut(QKeySequence(Qt::CTRL | Qt::Key_Comma));
    settings->setMenuRole(QAction::NoRole);
    QAction *quitA = m_menu.addAction("Quit K2ctl", this, &TrayApp::quit);
    quitA->setShortcut(QKeySequence(Qt::CTRL | Qt::Key_Q));
    quitA->setMenuRole(QAction::NoRole);
}

// One submenu per slot; inside, profiles grouped by vendor. Choosing one rewrites that slot's
// material record on the printer (through setMaterial, which explains a refusal).
void TrayApp::buildFilamentMenu(QMenu *menu) {
    const QJsonObject cfs = m_status.value("cfs").toObject();
    const bool printing = state() == "printing";
    const QJsonArray boxes = cfs.value("boxes").toArray();
    if (!m_online || boxes.isEmpty()) {
        menu->addAction(m_online ? "No filament boxes reported" : "offline")->setEnabled(false);
        return;
    }
    const qreal dpr = qApp->devicePixelRatio();
    static const QRegularExpression flexRe("TPU|TPE|FLEX", QRegularExpression::CaseInsensitiveOption);
    for (const QJsonValue &bv : boxes) {
        const QJsonObject box = bv.toObject();
        const int boxId = box.value("id").toInt();
        const bool cfsBay = box.value("type").toInt() == 0;
        for (const QJsonValue &sv : box.value("slots").toArray()) {
            const QJsonObject slot = sv.toObject();
            const int slotId = slot.value("id").toInt();
            const bool feeding = slot.value("selected").toBool() || cfs.value("active").toString() == slot.value("label").toString();
            const bool empty = slot.value("name").toString().isEmpty();
            QString label = slot.value("label").toString() + QString::fromUtf8("  ·  ") +
                            (empty ? QString("empty") : (slot.value("vendor").toString() + " " + slot.value("name").toString()).trimmed());
            if (feeding) label += QString::fromUtf8("  ● feeding");
            if (cfsBay && flexRe.match(slot.value("type").toString() + " " + slot.value("name").toString()).hasMatch()) label += "  TPU: use the external spool holder";
            QMenu *sm = menu->addMenu(label);
            sm->setIcon(QIcon(Viz::swatch(slotColors(slot), 16, 16, dpr, 4)));
            sm->menuAction()->setIconVisibleInMenu(true);
            if (!empty) {
                QAction *cur = sm->addAction(QString::fromUtf8("%1  ·  %2-%3 °C  ·  PA %4").arg(slot.value("type").toString())
                                                 .arg(slot.value("min_temp").toDouble(), 0, 'f', 0).arg(slot.value("max_temp").toDouble(), 0, 'f', 0).arg(slot.value("pressure").toDouble()));
                cur->setEnabled(false);
                sm->addSeparator();
            }
            if (printing && feeding) {
                sm->addAction("locked while feeding the print")->setEnabled(false);
                continue;
            }
            QMap<QString, QMenu *> vendors;
            for (const QJsonValue &pv : m_profiles) {
                const QJsonObject p = pv.toObject();
                const QString vendor = p.value("vendor").toString();
                if (!vendors.contains(vendor)) vendors[vendor] = sm->addMenu(vendor);
                const QString id = p.value("id").toString();
                const QJsonObject rule = p.value("cfs").toObject();
                const bool bad = cfsBay && p.contains("cfs") && !rule.value("ok").toBool();
                QAction *a = vendors[vendor]->addAction(QString::fromUtf8("%1  (%2 %3-%4°)%5").arg(p.value("name").toString(), p.value("type").toString())
                                                            .arg(p.value("min_temp").toInt()).arg(p.value("max_temp").toInt()).arg(bad ? "  (not for CFS)" : ""));
                QStringList tip;
                if (bad) tip << "Not CFS-compatible: " + rule.value("reason").toString();
                if (p.contains("dry")) tip << QString::fromUtf8("Dry %1 °C for %2 h").arg(p.value("dry").toObject().value("temp_c").toInt()).arg(p.value("dry").toObject().value("hours").toInt());
                for (const QJsonValue &wv : p.value("warnings").toArray()) tip << wv.toString();
                if (!tip.isEmpty()) a->setToolTip(tip.join("\n"));
                connect(a, &QAction::triggered, this, [this, boxId, slotId, id] { setMaterial(boxId, slotId, id, QString(), {}, false, nullptr); });
            }
            if (m_profiles.isEmpty()) sm->addAction("catalog not loaded yet")->setEnabled(false);
            sm->addSeparator();
            const QStringList curColors = slotColors(slot);
            sm->addAction("Change Color...", this, [this, boxId, slotId, curColors] {
                const QColor c = QColorDialog::getColor(QColor(curColors.isEmpty() ? "#ffffff" : curColors.first()), nullptr, "Slot color");
                if (c.isValid()) setMaterial(boxId, slotId, QString(), c.name(), {}, false, nullptr);
            });
            sm->addAction("Rainbow Spool...", this, [this, boxId, slotId, curColors] {
                bool ok = false;
                const QString text = QInputDialog::getText(nullptr, "Rainbow spool",
                                                           "Colors along the spool, comma separated (2 to 8 hex values).\nThe printer is told the middle one; the list is kept by k2ctl.",
                                                           QLineEdit::Normal, curColors.size() > 1 ? curColors.join(", ") : "#ff4d6d, #ffb000, #3ddc84, #2b8cff, #b56cff", &ok);
                if (!ok) return;
                QStringList cs;
                for (QString c : text.split(',', Qt::SkipEmptyParts)) {
                    c = c.trimmed();
                    if (!c.startsWith('#')) c.prepend('#');
                    if (QColor(c).isValid()) cs << c;
                }
                if (cs.size() < 2 || cs.size() > 8) {
                    say("A rainbow spool needs 2 to 8 valid #RRGGBB colors.", Toast::Warning);
                    return;
                }
                setMaterial(boxId, slotId, QString(), QString(), cs, false, nullptr);
            });
        }
    }
}

// Fans submenu: per fan an on/off toggle and preset percentages, plus the recommendation for
// the filament that is feeding (from /api/status fan_ctrl).
void TrayApp::buildFansMenu(QMenu *menu) {
    const QJsonObject ctrl = m_status.value("fan_ctrl").toObject();
    if (ctrl.isEmpty()) {
        menu->addAction("no fan data")->setEnabled(false);
        return;
    }
    const QJsonObject rec = ctrl.value("recommended").toObject();
    QAction *apply = menu->addAction(QString::fromUtf8("Apply Recommended: part %1%  ·  aux %2%  ·  chamber %3%")
                                         .arg(rec.value("part").toInt()).arg(rec.value("aux").toInt()).arg(rec.value("chamber").toInt()));
    apply->setToolTip(rec.value("source").toString());
    connect(apply, &QAction::triggered, this, &TrayApp::applyRecommendedFans);
    menu->addAction("    " + rec.value("source").toString())->setEnabled(false);
    menu->addSeparator();
    struct F {
        const char *key;
        const char *name;
    };
    static const F fansDef[] = {{"part", "Part Fan"}, {"aux", "Auxiliary Fan"}, {"chamber", "Chamber Fan"}};
    for (const F &f : fansDef) {
        const QJsonObject st = ctrl.value(f.key).toObject();
        const bool on = st.value("on").toBool();
        const int pct = st.value("pct").toInt();
        QMenu *sm = menu->addMenu(QString::fromUtf8("%1  ·  %2").arg(f.name, on ? QString("%1%").arg(pct) : QString("off")));
        QAction *toggle = sm->addAction("On");
        toggle->setCheckable(true);
        toggle->setChecked(on);
        const QString key = f.key;
        connect(toggle, &QAction::triggered, this, [this, key](bool v) { setFans(QJsonObject{{key + "_on", v}}); });
        sm->addSeparator();
        for (int preset : {0, 25, 50, 75, 100}) {
            QAction *a = sm->addAction(QString("%1 %").arg(preset));
            a->setCheckable(true);
            a->setChecked(on ? pct == preset : preset == 0);
            connect(a, &QAction::triggered, this, [this, key, preset] { setFans(QJsonObject{{key, preset}}); });
        }
        sm->addSeparator();
        const QString fname = f.name;
        connect(sm->addAction("Custom..."), &QAction::triggered, this, [this, key, pct, fname] {
            bool ok = false;
            const int v = QInputDialog::getInt(nullptr, QString("%1 speed").arg(fname), "Percent (0 = off)", pct, 0, 100, 5, &ok);
            if (ok) setFans(QJsonObject{{key, v}});
        });
    }
    if (!isActiveJob(state())) menu->addAction("idle: a print job takes the fans back over")->setEnabled(false);
}

// ---- actions ---------------------------------------------------------------------------------

void TrayApp::afterAction(const QString &what, const QJsonValue &v, const QString &err, int code) {
    if (!err.isEmpty()) {
        say(QString("%1 failed: %2%3").arg(what, err, code > 0 ? QString(" (HTTP %1)").arg(code) : QString()), Toast::Error);
        return;
    }
    (void)v;
    QTimer::singleShot(600, this, &TrayApp::poll);
}

void TrayApp::pausePrint(QWidget *parent) {
    if (!Viz::confirmControl(parent, "Pause the print?", "The nozzle parks and waits until you press Resume. Nothing resumes it on its own.", "Pause the print")) return;
    m_api.post("/api/print/pause", {}, [this](const QJsonValue &v, const QString &e, int c) {
        afterAction("Pause", v, e, c);
        if (e.isEmpty()) say("Pausing the print.", Toast::Success);
    }, this);
}

void TrayApp::resumePrint(QWidget *parent) {
    (void)parent;
    m_api.post("/api/print/resume", {}, [this](const QJsonValue &v, const QString &e, int c) {
        afterAction("Resume", v, e, c);
        if (e.isEmpty()) say("Resuming the print.", Toast::Success);
    }, this);
}

void TrayApp::cancelPrint(QWidget *parent) {
    const QString name = jobTitle(jobOf(m_status));
    if (!Viz::confirmControl(parent, name.isEmpty() ? QString("Cancel the print?") : QString("Cancel %1?").arg(name),
                             "The print stops and cannot be continued. The part so far stays on the bed.", "Cancel the print"))
        return;
    m_api.post("/api/print/cancel", QJsonObject{{"confirm", true}}, [this](const QJsonValue &v, const QString &e, int c) {
        afterAction("Cancel", v, e, c);
        if (e.isEmpty()) say("The print is being cancelled.", Toast::Warning);
    }, this);
}

void TrayApp::setLight(bool on) {
    m_api.post("/api/light", QJsonObject{{"on", on}}, [this, on](const QJsonValue &v, const QString &e, int c) {
        afterAction("Chamber light", v, e, c);
        if (e.isEmpty()) {
            m_status["light"] = on;
            emit statusUpdated(m_status);
        }
    }, this);
}

void TrayApp::setFans(const QJsonObject &body) {
    m_api.post("/api/fans", body, [this](const QJsonValue &v, const QString &e, int c) { afterAction("Fans", v, e, c); }, this);
}

void TrayApp::applyRecommendedFans() {
    m_api.post("/api/fans/recommended", {}, [this](const QJsonValue &v, const QString &e, int c) {
        afterAction("Recommended fans", v, e, c);
        if (e.isEmpty()) {
            const QJsonObject a = v.toObject().value("applied").toObject();
            say(QString::fromUtf8("Fans set: part %1%  ·  aux %2%  ·  chamber %3%  (%4)").arg(a.value("part").toInt()).arg(a.value("aux").toInt()).arg(a.value("chamber").toInt()).arg(a.value("source").toString()),
                Toast::Success);
        }
    }, this);
}

void TrayApp::setMaterial(int box, int slot, const QString &profile, const QString &color, const QStringList &colors, bool force, QWidget *parent) {
    QJsonObject body;
    if (!profile.isEmpty()) body["profile"] = profile;
    if (!color.isEmpty()) body["color"] = color;
    if (!colors.isEmpty()) body["colors"] = QJsonArray::fromStringList(colors);
    if (force) body["force"] = true;
    QPointer<QWidget> par(parent);
    m_api.post(QString("/api/cfs/%1/%2/material").arg(box).arg(slot), body, [this, box, slot, profile, color, colors, par](const QJsonValue &v, const QString &e, int code) {
        const QJsonObject o = v.toObject();
        if (code == 409 && o.value("cfs_incompatible").toBool()) {
            const bool hard = o.value("hard").toBool();
            const QString reason = o.value("reason").toString(), msg = o.value("error").toString();
            if (hard) {
                QMessageBox mb(QMessageBox::Critical, "The CFS cannot feed this", "<b>" + msg.toHtmlEscaped() + "</b>", QMessageBox::Ok, par);
                mb.setInformativeText("Flexible filament binds in the CFS hub, so k2ctl refuses it for a CFS bay outright; there is no \"load anyway\". "
                                      "Put the spool on the external holder (EXT) and set it there.");
                mb.exec();
                return;
            }
            QMessageBox mb(QMessageBox::Warning, "Not CFS-compatible", "<b>" + msg.toHtmlEscaped() + "</b>", QMessageBox::NoButton, par);
            mb.setInformativeText(QString("%1\n\nCreality's guidance is to print it from the external spool holder. Record it in this CFS bay anyway?").arg(reason));
            QPushButton *anyway = mb.addButton("Load Anyway", QMessageBox::DestructiveRole);
            QPushButton *keep = mb.addButton("Cancel", QMessageBox::RejectRole);
            mb.setDefaultButton(keep);
            mb.setEscapeButton(keep);
            mb.exec();
            if (mb.clickedButton() == anyway) setMaterial(box, slot, profile, color, colors, true, par);
            return;
        }
        if (!e.isEmpty()) {
            say(QString("Setting the bay failed: %1").arg(e), Toast::Error);
            return;
        }
        const QJsonObject m = o.value("material").toObject();
        say(QString("%1 set to %2 %3").arg(o.value("slot").toString(), m.value("Vendor").toString(), m.value("Name").toString()).simplified(), Toast::Success);
        QTimer::singleShot(900, this, &TrayApp::poll);
    }, this);
}

// ---- windows ---------------------------------------------------------------------------------

void TrayApp::notify(const QString &title, const QString &msg, QSystemTrayIcon::MessageIcon icon) {
    if (!m_settings.notifications) return;
    m_tray.showMessage(title, msg, icon, 8000);
}

void TrayApp::say(const QString &text, Toast::Kind kind) {
    if (m_main && m_main->isVisible() && Toast::show(m_main, text, kind)) return;
    if (kind == Toast::Error || kind == Toast::Warning) m_tray.showMessage("K2ctl", text, kind == Toast::Error ? QSystemTrayIcon::Critical : QSystemTrayIcon::Warning, 6000);
    else if (m_settings.notifications) m_tray.showMessage("K2ctl", text, QSystemTrayIcon::Information, 4000);
}

MainWindow *TrayApp::mainWindow() {
    if (!m_main) m_main = new MainWindow(this);
    return m_main;
}

void TrayApp::openMain(const QString &section) {
    MainWindow *w = mainWindow();
    if (!section.isEmpty()) w->showSection(section);
    w->present();
}

void TrayApp::openSettings() { openMain("settings"); }

void TrayApp::openDashboard() {
    if (m_api.configured()) QDesktopServices::openUrl(m_api.baseUrl());
    else openSettings();
}

void TrayApp::openCostWindow(const QStringList &files) {
    if (!m_costWin) {
        m_costWin = new CostWindow(this);
        m_costWin->setAttribute(Qt::WA_DeleteOnClose);
    }
    m_costWin->show();
    m_costWin->raise();
    m_costWin->activateWindow();
    if (!files.isEmpty()) m_costWin->addFiles(files);
    else m_costWin->browse();
}

void TrayApp::settingsSaved(const AppSettings &s) {
    const bool serverChanged = s.server != m_settings.server;
    applySettings(s);
    if (serverChanged) {
        m_online = false;
        m_profiles = QJsonArray();
        m_ledger = QJsonObject();
        m_version = QJsonObject();
    }
    poll();
}

void TrayApp::quit() { qApp->quit(); }
