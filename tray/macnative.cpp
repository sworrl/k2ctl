#include "macnative.h"

#include <QApplication>
#include <QWidget>
#include <cstring>

#ifdef Q_OS_MACOS
extern "C" void k2_mac_set_activation_regular(int regular);
extern "C" void k2_mac_sidebar_material(void *nsview, double width);
extern "C" void *k2_h264_create(void (*cb)(void *user, const unsigned char *bgra, int w, int h, int stride), void *user);
extern "C" void k2_h264_destroy(void *h);
extern "C" void k2_h264_reset(void *h);
extern "C" void k2_h264_push(void *h, const unsigned char *data, size_t len);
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

MacNative::H264Decoder::H264Decoder(FrameCb cb) : m_cb(std::move(cb)) {
#ifdef Q_OS_MACOS
    m_handle = k2_h264_create(&H264Decoder::onFrame, this);
#endif
}

MacNative::H264Decoder::~H264Decoder() {
#ifdef Q_OS_MACOS
    if (m_handle) k2_h264_destroy(m_handle);
#endif
}

bool MacNative::H264Decoder::supported() {
#ifdef Q_OS_MACOS
    return true;
#else
    return false;
#endif
}

void MacNative::H264Decoder::push(const QByteArray &annexB) {
#ifdef Q_OS_MACOS
    if (m_handle && !annexB.isEmpty()) {
        k2_h264_push(m_handle, reinterpret_cast<const unsigned char *>(annexB.constData()), size_t(annexB.size()));
    }
#else
    (void)annexB;
#endif
}

void MacNative::H264Decoder::reset() {
#ifdef Q_OS_MACOS
    if (m_handle) k2_h264_reset(m_handle);
#endif
}

void MacNative::H264Decoder::onFrame(void *user, const unsigned char *bgra, int w, int h, int stride) {
    auto *self = static_cast<H264Decoder *>(user);
    if (!self || !self->m_cb || !bgra || w <= 0 || h <= 0 || stride < w * 4) return;
    QImage img(w, h, QImage::Format_RGB32);
    for (int y = 0; y < h; ++y) {
        std::memcpy(img.scanLine(y), bgra + size_t(y) * size_t(stride), size_t(w) * 4);
    }
    self->m_cb(img);
}

