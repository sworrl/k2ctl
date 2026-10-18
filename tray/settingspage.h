#pragma once
#include "appsettings.h"
#include "page.h"

class QCheckBox;
class QComboBox;
class QLabel;
class QLineEdit;
class QPushButton;
class QSpinBox;

// The Settings section: the backend URL with a connection check, polling, notifications, start
// at login, appearance, the camera fallback and the slicer for the estimator.
class SettingsPage : public Page {
    Q_OBJECT
public:
    explicit SettingsPage(TrayApp *app, QWidget *parent = nullptr);
    AppSettings values() const { return m_s; }
    // back to the saved values (Revert, or the section opened again)
    void load(const AppSettings &s);

signals:
    void saved(const AppSettings &s);

private:
    void check(bool thenSave);
    void save();
    AppSettings m_s;
    QLineEdit *m_server, *m_mjpeg, *m_slicer;
    QSpinBox *m_poll, *m_camera;
    QCheckBox *m_notify, *m_login, *m_monoIcon;
    QComboBox *m_appearance;
    QLabel *m_status;
    QPushButton *m_save, *m_check;
};
