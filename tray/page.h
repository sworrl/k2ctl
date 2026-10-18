#pragma once
#include <QWidget>

class TrayApp;

// A section of the K2ctl window. The window tells a page when it is the one on screen, so
// pages with their own timers (camera stills, timelapse frames, the model) run only then.
class Page : public QWidget {
    Q_OBJECT
public:
    explicit Page(TrayApp *app, QWidget *parent = nullptr) : QWidget(parent), m_app(app) {}
    virtual void setActive(bool on) { m_active = on; }
    bool active() const { return m_active; }
    // the header's refresh button and ⌘R
    Q_INVOKABLE virtual void refresh() {}

protected:
    TrayApp *m_app;
    bool m_active = false;
};
