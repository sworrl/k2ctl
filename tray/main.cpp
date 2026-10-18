#include <QApplication>
#include <QDir>
#include <QHeaderView>
#include <QJsonArray>
#include <QJsonObject>
#include <QMessageBox>
#include <QPainter>
#include <QSystemTrayIcon>
#include <QTextStream>
#include <QTimer>

#include "appicon.h"
#include "appsettings.h"
#include "client.h"
#include "costpage.h"
#include "macnative.h"
#include "mainwindow.h"
#include "symbols.h"
#include "theme.h"
#include "tray.h"
#include "util.h"

// K2ctl: the menu bar app for the Creality K2 through k2ctl.
//
//   K2ctl                            the menu bar app
//   K2ctl --check [URL]              connect (to URL, or the saved backend), print the result, exit
//   K2ctl --write-icon F SIZE        write the app icon as a PNG (packaging)
//   K2ctl --open [SECTION]           open the K2ctl window at start (overview, model, camera, ...)
//   K2ctl --cost [FILE...]           only the print cost estimator window (for "Open with")
//   K2ctl --screenshot DIR           open every section, save each as a PNG in DIR, exit. Reads
//                                    the printer; never sends a control command.
class HeaderMinimum : public QObject {
public:
    using QObject::QObject;
    bool eventFilter(QObject *o, QEvent *e) override {
        if (e->type() == QEvent::Polish)
            if (auto *h = qobject_cast<QHeaderView *>(o))
                if (h->orientation() == Qt::Horizontal) h->setMinimumSectionSize(qMax(h->minimumSectionSize(), 72));
        return false;
    }
};

int main(int argc, char **argv) {
    QApplication app(argc, argv);
    app.setApplicationName("K2ctl");
    app.setOrganizationName("FalconTechnix");
    app.setOrganizationDomain("falcontechnix.com");
    app.setApplicationVersion(K2CTL_VERSION);
    app.setWindowIcon(AppIcon::appIcon());
    Viz::applyPalette();
    Viz::installStyle();
    app.installEventFilter(new HeaderMinimum(&app));
    const QStringList args = app.arguments();
    QTextStream out(stdout);

    if (args.size() >= 4 && args.at(1) == "--write-icon") return AppIcon::writePng(args.at(2), args.at(3).toInt()) ? 0 : 1;
    // --tray-shots DIR: the menu bar item in every stage look, on a dark and a light bar, at 4x,
    // colour and template (mono) versions, plus one contact sheet per bar
    if (args.size() >= 3 && args.at(1) == "--tray-shots") {
        QDir().mkpath(args.at(2));
        struct Shot {
            const char *name, *look, *glyph;
            double progress;
            bool attention, hot, light;
        };
        static const Shot shots[] = {
            {"offline", "offline", "", -1, false, false, false},
            {"klipper-startup", "klipper", "dots", -1, false, false, false},
            {"klipper-shutdown", "klipper", "bolt", -1, false, false, false},
            {"idle", "idle", "", -1, false, false, false},
            {"idle-light", "idle", "", -1, false, false, true},
            {"idle-hot", "idle", "", -1, false, true, true},
            {"fault", "fault", "", -1, false, false, true},
            {"heating-nozzle", "heating", "flame", 0.62, false, false, true},
            {"cooling", "cooling", "snow", -1, false, true, false},
            {"prep", "setup", "list", 0.4, false, false, true},
            {"setup-homing", "setup", "home", -1, false, false, true},
            {"setup-preheat-bed", "setup", "flame", 0.82, false, false, true},
            {"setup-preheat-nozzle", "setup", "flame", 0.79, false, false, true},
            {"setup-probing-bed", "setup", "grid", -1, false, false, true},
            {"setup-z-calibration", "setup", "zcal", -1, false, false, true},
            {"setup-nozzle-clean", "setup", "wipe", -1, false, false, true},
            {"setup-purge", "setup", "drop", -1, false, false, true},
            {"setup-preparing", "setup", "dots", -1, false, false, true},
            {"printing-07", "printing", "", 0.07, false, false, true},
            {"printing-42", "printing", "", 0.42, false, false, true},
            {"printing-90-fault", "printing", "", 0.9, true, false, true},
            {"pausing", "pausing", "", -1, false, false, true},
            {"paused", "paused", "", 0.42, false, false, true},
            {"resuming", "resuming", "", -1, false, false, true},
            {"cancelling", "cancelling", "", -1, false, false, true},
            {"cancelled", "cancelled", "", -1, false, false, false},
            {"complete", "complete", "", 1, false, true, true},
            {"error", "error", "", -1, true, false, true},
            {"cfs-load", "busy", "load", 0.33, false, false, true},
            {"cfs-unload", "busy", "unload", -1, false, false, true},
            {"unclog-jog", "busy", "jog", 0.5, false, false, true},
            {"unclog-prompt", "busy", "ask", 0.8, false, false, true},
        };
        const int n = int(sizeof(shots) / sizeof(shots[0]));
        int fails = 0;
        for (bool dark : {true, false}) {
            const QColor bg = dark ? QColor(40, 40, 44) : QColor(236, 236, 240);
            // contact sheet: colour row over template row, one column per stage
            const int cell = 22 * 4, pad = 12;
            QImage sheet((cell + pad) * n + pad, (cell + pad) * 2 + pad, QImage::Format_ARGB32_Premultiplied);
            sheet.fill(bg);
            QPainter sp(&sheet);
            for (int i = 0; i < n; ++i) {
                const Shot &sh = shots[i];
                Symbols::Bar b;
                b.look = sh.look;
                b.glyph = sh.glyph;
                b.progress = sh.progress;
                b.attention = sh.attention;
                b.hot = sh.hot;
                b.light = sh.light;
                const QString f = QString("%1/tray-%2-%3.png").arg(args.at(2), sh.name, dark ? "dark" : "light");
                QPixmap pm = Symbols::menuBarColorPixmap(b, 0.3, dark, 22, 4.0);
                QImage img(pm.size(), QImage::Format_ARGB32_Premultiplied);
                img.fill(bg);
                QPainter p(&img);
                p.drawPixmap(0, 0, pm);
                p.end();
                if (!img.save(f)) fails++;
                else out << "wrote " << f << "\n";
                sp.drawImage(QRectF(pad + i * (cell + pad), pad, cell, cell), pm.toImage());
                // the template image, tinted as macOS would for this bar
                QPixmap mask = Symbols::menuBarIcon(b).pixmap(QSize(22, 22), 4.0);
                QImage tint = mask.toImage().convertToFormat(QImage::Format_ARGB32_Premultiplied);
                QPainter tp(&tint);
                tp.setCompositionMode(QPainter::CompositionMode_SourceIn);
                tp.fillRect(tint.rect(), dark ? QColor(245, 245, 247) : QColor(29, 29, 31));
                tp.end();
                sp.drawImage(QRectF(pad + i * (cell + pad), pad * 2 + cell, cell, cell), tint);
            }
            sp.end();
            const QString f = QString("%1/tray-sheet-%2.png").arg(args.at(2), dark ? "dark" : "light");
            if (!sheet.save(f)) fails++;
            else out << "wrote " << f << "\n";
        }
        return fails ? 1 : 0;
    }

    if (args.size() >= 2 && args.at(1) == "--check") {
        AppSettings s = AppSettings::load();
        if (args.size() >= 3 && !args.at(2).startsWith("-")) s.server = args.at(2);
        out << "backend     " << s.server << "\n";
        out.flush();
        if (s.server.isEmpty()) {
            out << "error       no backend URL (K2ctl --check http://<printer-ip>:8085, or set it in Settings)\n";
            return 1;
        }
        ApiClient api;
        api.configure(s.server);
        int rc = 1;
        auto *pending = new int(3);
        auto done = [&, pending] {
            if (--*pending == 0) {
                out.flush();
                app.exit(rc);
            }
        };
        api.get("/api/version", [&](const QJsonValue &v, const QString &err, int) {
            out << "k2ctl       " << (err.isEmpty() ? v.toObject().value("version").toString() : "? (" + err + ")") << "\n";
            done();
        });
        api.get("/api/status", [&](const QJsonValue &v, const QString &err, int) {
            if (!err.isEmpty()) {
                out << "error       " << err << "\n";
            } else {
                const QJsonObject st = v.toObject();
                const QJsonObject pr = st.value("printer").toObject(), job = st.value("job").toObject(), temps = st.value("temps").toObject();
                auto tt = [&](const QString &k) {
                    const QJsonObject o = temps.value(k).toObject();
                    return QString("%1/%2").arg(o.value("actual").toDouble(), 0, 'f', 1).arg(o.value("target").toDouble(), 0, 'f', 0);
                };
                out << "printer     " << pr.value("name").toString() << " (" << pr.value("model").toString() << ", " << pr.value("hostname").toString() << ")\n"
                    << "state       " << stateText(job.value("state").toString("standby")) << "\n";
                if (st.contains("stage"))
                    out << "stage       " << stageLine(st) << " [" << stageGroup(st) << "/" << stageOf(st).value("key").toString() << "]"
                        << (stageOf(st).value("detail").toString().isEmpty() ? QString() : "  (" + stageOf(st).value("detail").toString() + ")") << "\n";
                if (isActiveJob(job.value("state").toString()))
                    out << "job         " << job.value("file").toString() << " " << QString::number(job.value("progress").toDouble(), 'f', 1) << "%, " << fmtDur(job.value("time_left_s").toInt())
                        << " left (done " << fmtClock(job.value("time_left_s").toInt()) << "), file " << QString::number(job.value("file_progress").toDouble(), 'f', 1) << "%\n";
                out << "temps       nozzle " << tt("nozzle") << "  bed " << tt("bed") << "  chamber " << tt("chamber") << "\n";
                const QJsonObject cfs = st.value("cfs").toObject();
                int nslots = 0;
                for (const QJsonValue &b : cfs.value("boxes").toArray()) nslots += b.toObject().value("slots").toArray().size();
                out << "cfs         " << (cfs.value("connected").toBool() ? "connected" : "not connected") << ", " << cfs.value("boxes").toArray().size() << " box(es), " << nslots
                    << " slot(s), feeding " << cfs.value("active").toString("-") << "\n"
                    << "light       " << (st.value("light").toBool() ? "on" : "off") << "\n"
                    << "sources     moonraker " << (st.value("sources").toObject().value("moonraker").toBool() ? "ok" : "down") << ", device socket "
                    << (st.value("sources").toObject().value("cxws").toBool() ? "ok" : "down") << "\n";
                rc = 0;
            }
            done();
        });
        api.get("/api/jobs", [&](const QJsonValue &v, const QString &err, int) {
            if (err.isEmpty()) {
                const QJsonObject t = v.toObject().value("totals").toObject();
                out << "ledger      " << t.value("jobs").toInt() << " jobs, " << money(t.value("cost").toDouble(), v.toObject().value("settings").toObject().value("currency").toString("$")) << " in all\n";
            } else {
                out << "ledger      " << err << "\n";
            }
            done();
        });
        QTimer::singleShot(20000, &app, [&] {
            out << "timed out\n";
            app.exit(2);
        });
        return app.exec();
    }

    if (args.size() >= 2 && args.at(1) == "--cost") {
        app.setQuitOnLastWindowClosed(true);
        TrayApp tray;
        tray.openCostWindow(args.mid(2));
        return app.exec();
    }

    app.setQuitOnLastWindowClosed(false);
    if (!QSystemTrayIcon::isSystemTrayAvailable() && !args.contains("--screenshot")) {
        QMessageBox::critical(nullptr, "K2ctl", "No system tray available on this desktop.");
        return 1;
    }
    if (!args.contains("--screenshot") && !qEnvironmentVariableIsSet("K2CTL_SERVER")) ensureStartAtLoginDefault();
    TrayApp tray;
    // the last K2ctl window closed: back to a menu bar item only (no Dock icon)
    QObject::connect(&app, &QGuiApplication::lastWindowClosed, &app, [] { MacNative::setDockVisible(false); });

    const int oi = args.indexOf("--open");
    if (oi > 0) {
        const QString section = oi + 1 < args.size() && !args.at(oi + 1).startsWith("-") ? args.at(oi + 1) : QString("overview");
        QTimer::singleShot(300, &tray, [&tray, section] { tray.openMain(section); });
    }
    const int si = args.indexOf("--screenshot");
    if (si > 0 && si + 1 < args.size()) {
        const QString dir = args.at(si + 1);
        QDir().mkpath(dir);
        auto shot = [dir](QWidget *w, const QString &name) {
            if (w && w->isVisible()) w->grab().save(QString("%1/%2.png").arg(dir, name));
        };
        int at = 4000;
        QTimer::singleShot(at, &tray, [&tray] { tray.openMain("overview"); });
        for (const QString &s : MainWindow::sectionKeys()) {
            // the model parses the file and the timelapse fetches frames: give them longer
            const int dwell = s == "model" ? 14000 : s == "timelapse" || s == "overview" || s == "costs" ? 7000 : 3500;
            at += 1500;
            QTimer::singleShot(at, &tray, [&tray, s] { tray.mainWindow()->showSection(s); });
            QTimer::singleShot(at + dwell, &tray, [&tray, s, shot] { shot(tray.mainWindow(), s); });
            at += dwell;
        }
        QTimer::singleShot(at + 1500, &app, [&app] { app.quit(); });
    }
    return app.exec();
}
