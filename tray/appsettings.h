#pragma once
#include <QString>

// Backend URL and preferences in QSettings (FalconTechnix/K2ctl). The first run takes the
// backend from the old tray's ~/.config/k2ctl/tray.conf (k2ctl/tray) when there is one, so the
// Linux installer's `backend=` line keeps working.
struct AppSettings {
    QString server;        // http://192.168.13.215:8085
    int pollMs = 2000;     // /api/status poll
    int cameraMs = 1000;   // Camera page still refresh
    bool notifications = true;
    bool startAtLogin = false;
    QString appearance = "dark"; // dark | light
    bool monochromeIcon = false; // macOS: a template (one-colour) menu bar item instead of the colour ring
    QString mjpeg;         // optional MJPEG fallback for the camera page (K1-series printers)
    QString slicer;        // Creality Print binary for slicing an unsliced .3mf in the estimator

    static AppSettings load();
    bool save(QString *err);
    bool ready() const { return !server.isEmpty(); }
};

bool setStartAtLogin(bool on, QString *err);
void ensureStartAtLoginDefault();
bool startAtLoginEnabled();
