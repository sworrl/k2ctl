#pragma once
#include "page.h"

class QLabel;

// K2ctl and the k2ctl it talks to: versions, the printer, where things are.
class AboutPage : public Page {
    Q_OBJECT
public:
    explicit AboutPage(TrayApp *app, QWidget *parent = nullptr);
    void refresh() override;

private:
    QLabel *m_appLine, *m_backend, *m_printer;
};
