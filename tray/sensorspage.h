#pragma once
#include <QJsonObject>

#include "page.h"

class QTreeWidget;
class QLabel;
class QLineEdit;
class SensorGraphicDelegate;

// Every temperature, fan, CFS reading, Klipper sensor object and raw device-socket field,
// refreshed on every status update, each row with a live graphic (gauge, sparkline, fan arc,
// LED, swatch) in the third column.
class SensorsPage : public Page {
    Q_OBJECT
public:
    explicit SensorsPage(TrayApp *app, QWidget *parent = nullptr);
    void refresh() override;

private:
    void rebuild(const QJsonObject &status);
    void filter();
    QTreeWidget *m_tree;
    QLabel *m_footer;
    QLineEdit *m_search;
    QJsonObject m_last;
    SensorGraphicDelegate *m_gfx;
};
