#include "macnative.h"

#include <QApplication>
#include <QWidget>

#ifdef Q_OS_MACOS
extern "C" void k2_mac_set_activation_regular(int regular);
extern "C" void k2_mac_sidebar_material(void *nsview, double width);
#endif

void MacNative::setDockVisible(bool on) {
#ifdef Q_OS_MACOS
    if (!on) {
        // stay a regular app while any other K2ctl window (a dialog, a picker) is open
        for (QWidget *w : QApplication::topLevelWidgets())
            if (w->isVisible() && w->isWindow() && !w->testAttribute(Qt::WA_DontShowOnScreen) && w->windowType() != Qt::Popup &&
                w->windowType() != Qt::ToolTip && !w->inherits("QMenu"))
                return;
    }
    k2_mac_set_activation_regular(on ? 1 : 0);
#else
    (void)on;
#endif
}

bool MacNative::sidebarMaterial(QWidget *window, int width) {
#ifdef Q_OS_MACOS
    if (!qEnvironmentVariableIsSet("K2CTL_VIBRANCY")) return false;
    k2_mac_sidebar_material(reinterpret_cast<void *>(window->winId()), width);
    return true;
#else
    (void)window;
    (void)width;
    return false;
#endif
}
