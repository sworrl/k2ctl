#pragma once
#include <QDialog>
#include <QFrame>
#include <QJsonObject>

#include "page.h"

class QLabel;
class QLineEdit;
class QPushButton;
class QTreeWidget;
class QVBoxLayout;

// One bay: the spool colour big, the label, what is loaded, the temperatures, a FEEDING pill.
// Click to pick a profile.
class BayTile : public QFrame {
    Q_OBJECT
public:
    explicit BayTile(QWidget *parent = nullptr);
    void setSlot(const QJsonObject &box, const QJsonObject &slot, bool feeding, bool printing);
    int boxId() const { return m_box; }
    int slotId() const { return m_slot; }
signals:
    void clicked(int box, int slot);

protected:
    void mouseReleaseEvent(QMouseEvent *e) override;
    void enterEvent(QEnterEvent *) override;
    void leaveEvent(QEvent *) override;

private:
    int m_box = 0, m_slot = 0;
    QLabel *m_swatch, *m_label, *m_name, *m_sub, *m_pill, *m_note;
};

// Pick a profile for a bay: search, grouped by vendor, CFS compatibility shown up front (with the
// reason), plus a colour and a rainbow list. Setting goes through TrayApp, which explains a 409.
class ProfilePicker : public QDialog {
    Q_OBJECT
public:
    ProfilePicker(TrayApp *app, const QJsonObject &box, const QJsonObject &slot, QWidget *parent);

private:
    void fill();
    TrayApp *m_app;
    QJsonObject m_box, m_slot;
    QLineEdit *m_search;
    QTreeWidget *m_tree;
    QLabel *m_why;
    QPushButton *m_set;
};

// The CFS page: every box with its bays.
class CfsPage : public Page {
    Q_OBJECT
public:
    explicit CfsPage(TrayApp *app, QWidget *parent = nullptr);
    void refresh() override;

private:
    void rebuild();
    void openPicker(int box, int slot);
    QVBoxLayout *m_boxes;
    QLabel *m_summary;
    QList<QWidget *> m_cards;
};
