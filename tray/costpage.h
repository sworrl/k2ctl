#pragma once
#include <QHash>
#include <QJsonObject>
#include <QList>
#include <QPixmap>
#include <QTemporaryDir>
#include <QUrl>
#include <QWidget>

#include "page.h"

class QLabel;
class QPushButton;
class QTextBrowser;
class QTreeWidget;
class TrayApp;

// The print cost estimator: pick (or drop) sliced .gcode files or Creality Print .3mf projects
// and k2ctl prices them with the same prices and power figures as the ledger. The first 600 KB
// and the last 80 KB of the gcode go to POST /api/costs/estimate. A .3mf saved without slicing
// is sliced with the Creality Print command line first, one estimate per plate.
class CostPanel : public QWidget {
    Q_OBJECT
public:
    explicit CostPanel(TrayApp *app, QWidget *parent = nullptr);
    void browse();
    void addFiles(const QStringList &paths);
    int pending() const { return m_pending; }

signals:
    void settled();

protected:
    void dragEnterEvent(class QDragEnterEvent *e) override;
    void dropEvent(class QDropEvent *e) override;

private:
    struct Item {
        QString source; // the file the user picked
        QString label;  // file name, plus the plate for a .3mf
        QJsonObject est;
        QString error;
    };
    void handle3mf(const QString &path);
    void estimateGcode(const QString &gcodePath, const QString &source, const QString &label);
    void render();
    void setBusy(const QString &msg);
    TrayApp *m_app;
    QList<Item> m_items;
    int m_pending = 0;
    QList<QTemporaryDir *> m_tmp;
    QTemporaryDir m_thumbs;
    QLabel *m_status, *m_drop;
    QTextBrowser *m_view;
    QPushButton *m_clear;
};

// The Costs page: the ledger (GET /api/jobs) with totals and thumbnails, and the estimator.
class CostPage : public Page {
    Q_OBJECT
public:
    explicit CostPage(TrayApp *app, QWidget *parent = nullptr);
    void refresh() override;
    void setActive(bool on) override;

protected:
    void dragEnterEvent(class QDragEnterEvent *e) override;
    void dropEvent(class QDropEvent *e) override;

private:
    void applyLedger();
    void fetchThumb(const QString &id);
    QLabel *m_tileValue[5], *m_tileSub[5];
    QTreeWidget *m_table;
    QLabel *m_note;
    CostPanel *m_estimator;
    QHash<QString, QPixmap> m_thumbs;
    QSet<QString> m_thumbWanted;
};

// The estimator in a window of its own: `K2ctl --cost FILE...` and "Open with".
class CostWindow : public QWidget {
    Q_OBJECT
public:
    explicit CostWindow(TrayApp *app, QWidget *parent = nullptr);
    void browse() { m_panel->browse(); }
    void addFiles(const QStringList &paths) { m_panel->addFiles(paths); }

private:
    CostPanel *m_panel;
};
