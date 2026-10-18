#pragma once
#include <QIcon>
#include <QPixmap>
#include <QString>

// Two icons. The app icon (window, Dock, About, the .icns) is the repo's own artwork,
// assets/k2ctl-icon-1024.png, compiled in as ":/k2ctl-icon-1024.png" and scaled smoothly.
// The status glyph (a cyan nozzle on the night-blue tile with the spectrum stripe) is drawn in
// code with a state badge in the corner: none idle, accent printing (the badge fills with
// progress), amber paused, red error or offline, green complete; the tray on Linux and Windows
// uses it, the macOS menu bar uses the template image in Symbols.
namespace AppIcon {
// Heating (amber, fills with the heater), Setup (cyan, start gcode), Busy (violet: CFS, unclog)
enum class State { Idle, Printing, Paused, Error, Complete, Offline, Heating, Setup, Busy };
QPixmap pixmap(State st, double progress = -1, int size = 128, bool attention = false);
// attention: a red dot top left while the printer reports errors
QIcon icon(State st, double progress = -1, bool attention = false);
// the app icon at size px (square), from the embedded artwork
QPixmap appPixmap(int size);
QIcon appIcon();
// the app icon as a PNG at size px (packaging)
bool writePng(const QString &path, int size);
}
