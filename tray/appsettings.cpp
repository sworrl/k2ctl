#include "appsettings.h"

#include <QCoreApplication>
#include <QDir>
#include <QFile>
#include <QFileInfo>
#include <QSaveFile>
#include <QSettings>
#include <QStandardPaths>
#include <QTextStream>

static QSettings settings() { return QSettings("FalconTechnix", "K2ctl"); }

static QString defaultSlicer() {
#if defined(Q_OS_MACOS)
    return "/Applications/Creality Print.app/Contents/MacOS/CrealityPrint";
#elif defined(Q_OS_WIN)
    return "C:/Program Files/Creality/Creality Print/CrealityPrint.exe";
#else
    return "/usr/bin/CrealityPrint";
#endif
}

AppSettings AppSettings::load() {
    QSettings s = settings();
    AppSettings a;
    a.server = s.value("server").toString();
    if (a.server.isEmpty()) {
        // the old tray's settings (k2ctl/tray: ~/.config/k2ctl/tray.conf on Linux)
        QSettings old("k2ctl", "tray");
        a.server = old.value("backend").toString();
        if (!a.server.isEmpty()) {
            s.setValue("server", a.server);
            if (old.contains("poll_ms")) s.setValue("poll_ms", qMax(1000, old.value("poll_ms").toInt()));
            if (old.contains("mjpeg")) s.setValue("mjpeg", old.value("mjpeg").toString());
            if (old.contains("slicer")) s.setValue("slicer", old.value("slicer").toString());
        }
    }
    a.pollMs = qBound(500, s.value("poll_ms", 2000).toInt(), 60000);
    a.cameraMs = qBound(250, s.value("camera_ms", 1000).toInt(), 30000);
    a.notifications = s.value("notifications", true).toBool();
    a.appearance = s.value("appearance", "dark").toString() == "light" ? "light" : "dark";
    a.monochromeIcon = s.value("monochrome_icon", false).toBool();
    a.mjpeg = s.value("mjpeg").toString();
    a.slicer = s.value("slicer", defaultSlicer()).toString();
    a.startAtLogin = startAtLoginEnabled();
    // one run against another backend (screenshots, a dev instance): nothing is saved
    const QString es = qEnvironmentVariable("K2CTL_SERVER");
    if (!es.isEmpty()) a.server = es;
    return a;
}

bool AppSettings::save(QString *err) {
    QSettings s = settings();
    server = server.trimmed();
    while (server.endsWith('/')) server.chop(1);
    s.setValue("server", server);
    s.setValue("poll_ms", pollMs);
    s.setValue("camera_ms", cameraMs);
    s.setValue("notifications", notifications);
    s.setValue("appearance", appearance);
    s.setValue("monochrome_icon", monochromeIcon);
    s.setValue("mjpeg", mjpeg.trimmed());
    s.setValue("slicer", slicer.trimmed());
    s.sync();
    QString e;
    if (startAtLogin != startAtLoginEnabled() && !setStartAtLogin(startAtLogin, &e)) {
        if (err) *err = e;
        return false;
    }
    return true;
}

// ---- start at login --------------------------------------------------------------------------
#if defined(Q_OS_MACOS)
static QString agentPath() { return QDir::homePath() + "/Library/LaunchAgents/com.falcontechnix.K2ctl.plist"; }
static QString appBundle() {
    QDir d(QCoreApplication::applicationDirPath()); // .../K2ctl.app/Contents/MacOS
    d.cdUp();
    d.cdUp();
    return d.absolutePath();
}
bool startAtLoginEnabled() { return QFile::exists(agentPath()); }
bool setStartAtLogin(bool on, QString *err) {
    if (!on) return QFile::remove(agentPath()) || !QFile::exists(agentPath());
    QDir().mkpath(QDir::homePath() + "/Library/LaunchAgents");
    QSaveFile f(agentPath());
    if (!f.open(QIODevice::WriteOnly)) {
        if (err) *err = f.errorString();
        return false;
    }
    QTextStream t(&f);
    // The binary itself, not `open -a`: launchd then starts it again after a crash (KeepAlive on
    // an unsuccessful exit), while Quit (exit 0) stays quit.
    t << "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"
         "<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n"
         "<plist version=\"1.0\"><dict>\n"
         "  <key>Label</key><string>com.falcontechnix.K2ctl</string>\n"
         "  <key>ProgramArguments</key><array><string>"
      << (appBundle() + "/Contents/MacOS/K2ctl").toHtmlEscaped()
      << "</string></array>\n"
         "  <key>RunAtLoad</key><true/>\n"
         "  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>\n"
         "  <key>ThrottleInterval</key><integer>30</integer>\n"
         "  <key>ProcessType</key><string>Interactive</string>\n"
         "</dict></plist>\n";
    t.flush();
    return f.commit();
}
#elif defined(Q_OS_WIN)
static QSettings runKey() { return QSettings("HKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\CurrentVersion\\Run", QSettings::NativeFormat); }
bool startAtLoginEnabled() { return runKey().contains("K2ctl"); }
bool setStartAtLogin(bool on, QString *) {
    QSettings k = runKey();
    if (on) k.setValue("K2ctl", "\"" + QDir::toNativeSeparators(QCoreApplication::applicationFilePath()) + "\"");
    else k.remove("K2ctl");
    k.sync();
    return true;
}
#else
static QString desktopPath() {
    const QString x = qEnvironmentVariable("XDG_CONFIG_HOME");
    return (x.isEmpty() ? QDir::homePath() + "/.config" : x) + "/autostart/k2ctl-tray.desktop";
}
bool startAtLoginEnabled() { return QFile::exists(desktopPath()); }
bool setStartAtLogin(bool on, QString *err) {
    if (!on) return QFile::remove(desktopPath()) || !QFile::exists(desktopPath());
    QDir().mkpath(QFileInfo(desktopPath()).absolutePath());
    QSaveFile f(desktopPath());
    if (!f.open(QIODevice::WriteOnly)) {
        if (err) *err = f.errorString();
        return false;
    }
    // In an AppImage the binary path is temporary; $APPIMAGE is the file to start.
    QString exe = qEnvironmentVariable("APPIMAGE");
    if (exe.isEmpty()) exe = QCoreApplication::applicationFilePath();
    QTextStream t(&f);
    t << "[Desktop Entry]\nType=Application\nName=K2ctl\nComment=Creality K2 status, controls, filament bays and costs\nExec=\"" << exe
      << "\"\nIcon=k2ctl\nTerminal=false\nX-GNOME-Autostart-enabled=true\n";
    t.flush();
    return f.commit();
}
#endif

// Start at login is on by default: the first run turns it on once (Settings can turn it off and
// it stays off). An enabled entry is rewritten each start so it points at this copy of the app.
void ensureStartAtLoginDefault() {
    QSettings s = settings();
    QString err;
    if (!s.value("start_at_login_default_applied").toBool()) {
        setStartAtLogin(true, &err);
        s.setValue("start_at_login_default_applied", true);
    } else if (startAtLoginEnabled()) {
        setStartAtLogin(true, &err);
    }
}
