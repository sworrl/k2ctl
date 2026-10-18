#pragma once
#include <QHash>
#include <QPointer>
#include <QStyledItemDelegate>
#include <QWidget>

class QLabel;
class QListWidget;
class QListWidgetItem;
class QStackedWidget;
class QToolButton;
class TrayApp;
class Page;
class SettingsPage;

// Sidebar rows: an icon in the accent colour, the name, a badge on the right; section headers
// are small mono labels. Selection is an accent capsule.
class SidebarDelegate : public QStyledItemDelegate {
public:
    using QStyledItemDelegate::QStyledItemDelegate;
    void paint(QPainter *p, const QStyleOptionViewItem &opt, const QModelIndex &idx) const override;
    QSize sizeHint(const QStyleOptionViewItem &opt, const QModelIndex &idx) const override;
};

// The K2ctl window: a sidebar of sections (Overview, Model, Timelapse, Camera, CFS, Costs,
// Sensors, Share, Settings, About) and the section on the right under a title bar with its
// actions. Closing the window hides it; the menu bar item keeps running.
class MainWindow : public QWidget {
    Q_OBJECT
public:
    explicit MainWindow(TrayApp *app);
    // overview model timelapse camera cfs costs sensors share settings about
    void showSection(const QString &key);
    QString section() const { return m_section; }
    void present();
    SettingsPage *settings();
    // the section's widget, created on first use
    QWidget *page(const QString &key);
    static QStringList sectionKeys();

protected:
    void closeEvent(QCloseEvent *e) override;
    void showEvent(QShowEvent *e) override;
    void hideEvent(QHideEvent *e) override;

private:
    void updateHeader();
    void updateBadges();
    void refreshCurrent();
    void addShortcuts();
    TrayApp *m_app;
    QListWidget *m_side;
    QStackedWidget *m_stack;
    QHash<QString, QWidget *> m_pages;
    QString m_section;
    QLabel *m_title, *m_subtitle, *m_conn;
    QToolButton *m_refresh, *m_browser;
    bool m_vibrant = false;
};
