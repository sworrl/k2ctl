#pragma once
#include <QColor>
#include <QIcon>
#include <QPixmap>
#include <QString>

class QPainter;
class QRectF;

// Monochrome line icons (1.5 pt strokes, round caps, drawn on a 16 pt grid), so the sidebar,
// toolbars and menus need no image files. Names follow the SF Symbol each one stands in for:
//
//   square.grid.2x2  cube  film  camera  square.stack.3d  dollarsign.circle  waveform
//   antenna.radiowaves  gearshape  info.circle  arrow.clockwise  globe  pause  play  stop
//   lightbulb  fan  checkmark.circle  xmark.circle  exclamationmark.triangle  chevron.left
//   chevron.right  printer  thermometer  drop  square.and.arrow.down  link  doc.text  plus
//   magnifyingglass  macwindow  bolt  clock  paintpalette  photo  cfs  nozzle
namespace Symbols {

// One icon: normal in color (the palette's text color when invalid), selected in white.
QIcon icon(const QString &name, const QColor &color = QColor(), int size = 16);
QPixmap pixmap(const QString &name, const QColor &color, int size, qreal dpr);
// Draws the symbol into r (square) with the given pen color.
void draw(QPainter &p, const QString &name, const QRectF &r, const QColor &color);

// What the menu bar item shows. look is the stage group from /api/status (offline, klipper,
// idle, busy, heating, cooling, setup, printing, pausing, paused, resuming, cancelling,
// cancelled, complete, error, fault); glyph the badge for the exact stage (flame, home, zcal,
// grid, wipe, drop, list, dots, load, unload, jog, ask, snow, bolt, or "" for the look's own).
// progress 0..1 fills the ring (print percent, heater actual over target), < 0 none.
struct Bar {
    QString look = "offline";
    QString glyph;
    double progress = -1;
    bool attention = false; // a fault or printer error: red dot top right
    bool hot = false;       // nozzle hot with no job: orange dot bottom left
    bool light = false;     // chamber light on: gold dot top left
};
// whether a look animates (the colour item redraws a few times a second while it does)
bool barAnimates(const Bar &b);

// The menu bar icon as a template image (black with alpha; macOS tints it for the menu bar's
// appearance): a nozzle, with the state drawn in the same ink: a ring that fills while printing
// or heating, an open arc while setting up or busy, a badge with the stage's glyph.
QIcon menuBarIcon(const Bar &bar);

// The colour menu bar item (macOS default): the nozzle in the bar's ink inside a ring.
// Printing fills the ring clockwise with k2ctl's spectrum, a light running along it (phase 0..1
// animates it). Heating fills it amber to red with the heater's progress and a pulsing head.
// Setup (start gcode) runs a spectrum comet round it with a cyan badge naming the step (home,
// zcal, grid, wipe, drop, flame). Busy (CFS, unclog, a macro) runs a violet comet with a
// violet badge; a routine waiting for an answer turns the badge into an amber "?". Pausing,
// resuming and cancelling run an amber or red comet with the pause, play or stop badge;
// paused amber, error red with "!", complete green with a check, cancelled red with a stop,
// fault the idle ring with a red "!" badge, Klipper down red with a bolt (grey dots while it
// starts), cooling blue with a snowflake, offline grey and struck through. The overlays are
// small corner dots. darkBar picks the ink for a dark or a light menu bar.
QIcon menuBarColorIcon(const Bar &bar, double phase, bool darkBar);
QPixmap menuBarColorPixmap(const Bar &bar, double phase, bool darkBar, int size, qreal dpr);

} // namespace Symbols
