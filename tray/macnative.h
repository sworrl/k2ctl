#pragma once

class QWidget;

// The few things Qt does not do for a menu bar app on macOS. No-ops elsewhere.
namespace MacNative {
// While a K2ctl window is open the app shows in the Dock and the app switcher (a regular app);
// with every window closed it is a menu bar item only again (LSUIElement).
void setDockVisible(bool on);
// The macOS sidebar material (vibrancy) behind the left `width` points of the window. The widget
// must have Qt::WA_TranslucentBackground and leave that strip unpainted. Returns false where
// there is no such material (other platforms), and the caller paints a plain sidebar instead.
// K2ctl paints its own ground by default; the material is opt-in (K2CTL_VIBRANCY=1).
bool sidebarMaterial(QWidget *window, int width);
}
