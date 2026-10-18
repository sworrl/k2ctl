#pragma once
#include <QHash>
#include <QJsonArray>
#include <QJsonObject>
#include <QMenu>
#include <QObject>
#include <QPointer>
#include <QSet>
#include <QSystemTrayIcon>
#include <QTimer>

#include "appsettings.h"
#include "client.h"
#include "symbols.h"
#include "toast.h"

class MainWindow;
class CostWindow;

// The menu bar item and the hub the pages share: one API client, /api/status polled every two
// seconds, the filament catalog, the print ledger, the backend version. The K2ctl window
// (MainWindow) holds the pages. Every control action goes through here, so the guard dialogs
// and the result messages are the same from the menu and from a page.
class TrayApp : public QObject {
    Q_OBJECT
public:
    explicit TrayApp(QObject *parent = nullptr);

    ApiClient *api() { return &m_api; }
    const AppSettings &settings() const { return m_settings; }
    const QJsonObject &status() const { return m_status; }
    const QJsonArray &profiles() const { return m_profiles; }
    const QJsonObject &ledger() const { return m_ledger; }
    const QJsonObject &version() const { return m_version; }
    QJsonObject profile(const QString &id) const;

    bool online() const { return m_online; }
    QString lastError() const { return m_lastError; }
    // printing, paused, complete, error, standby ... or offline
    QString state() const;
    // the stage group from /api/status "stage" (heating, setup, busy, ...) or offline, and the
    // stage in plain words ("Preheating nozzle 182/230 C")
    QString look() const;
    QString stageText() const;
    QString printerName() const;
    MainWindow *mainWindow();
    // one line for tooltips and --check: "Printing 95% · 0:14:42 left · nozzle 220/220° ..."
    QString summary() const;

public slots:
    void openMain(const QString &section = QString());
    void openSettings();
    void openDashboard();
    void openCostWindow(const QStringList &files = QStringList());
    void poll();
    void pollProfiles();
    void pollLedger();
    void settingsSaved(const AppSettings &s);
    void quit();
    void notify(const QString &title, const QString &msg, QSystemTrayIcon::MessageIcon icon = QSystemTrayIcon::Information);
    // news for the person: a toast on the window when it is open, else a notification for errors
    void say(const QString &text, Toast::Kind kind = Toast::Info);

    // ---- control, guarded where it should be; parent is for the dialogs
    void pausePrint(QWidget *parent = nullptr);
    void resumePrint(QWidget *parent = nullptr);
    void cancelPrint(QWidget *parent = nullptr);
    void setLight(bool on);
    // body keys part|aux|chamber (percent) and/or part_on|aux_on|chamber_on (bool)
    void setFans(const QJsonObject &body);
    void applyRecommendedFans();
    // profile: catalog id ("" keeps the material); color: one colour; colors: a rainbow list.
    // A 409 cfs_incompatible answer is explained; a soft refusal offers "Load anyway", a hard
    // one (flexible filament) does not.
    void setMaterial(int box, int slot, const QString &profile, const QString &color, const QStringList &colors, bool force = false, QWidget *parent = nullptr);

signals:
    void statusUpdated(const QJsonObject &status);
    void profilesUpdated(const QJsonArray &profiles);
    void ledgerUpdated(const QJsonObject &ledger);
    void connectionChanged(bool online, const QString &error);
    void versionUpdated();

private:
    void applySettings(const AppSettings &s);
    void applyStatus(const QJsonObject &st);
    void rebuildMenu();
    void buildFilamentMenu(QMenu *menu);
    void buildFansMenu(QMenu *menu);
    void updateIcon();
    Symbols::Bar bar() const;
    void afterAction(const QString &what, const QJsonValue &v, const QString &err, int code);

    AppSettings m_settings;
    ApiClient m_api;
    QSystemTrayIcon m_tray;
    QMenu m_menu;
    QTimer m_poll;
    QJsonObject m_status;
    QJsonArray m_profiles;
    QJsonObject m_ledger;
    QJsonObject m_version;
    bool m_online = false;
    QString m_lastError;
    QString m_prevState;
    QString m_prevFile;
    QString m_prevStageKey;
    bool m_primed = false;
    int m_tick = 0;
    // the menu bar item: redrawn only when what it shows changes; the light on the ring runs
    // a few frames a second while something runs (printing, heating, setup, busy) and not at
    // all otherwise
    QTimer m_iconAnim;
    double m_phase = 0;
    QString m_iconKey;
    QSet<QString> m_errorsSeen;
    QPointer<MainWindow> m_main;
    QPointer<CostWindow> m_costWin;
};
