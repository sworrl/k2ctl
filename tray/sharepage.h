#pragma once
#include <QJsonObject>
#include <QTimer>

#include "page.h"

class QCheckBox;
class QLabel;
class QLineEdit;
class QPlainTextEdit;
class QPushButton;
class QSpinBox;
class QFrame;

// Share my print status (docs/share.md): pair with a relay by pasting its link, choose what goes
// out, watch the feed (transport, acks, loss, seq), send a test, copy the embed snippet, unpair.
class SharePage : public Page {
    Q_OBJECT
public:
    explicit SharePage(TrayApp *app, QWidget *parent = nullptr);
    void setActive(bool on) override;
    void refresh() override;

private:
    void fetch();
    void apply(const QJsonObject &s);
    void post(const QJsonObject &body, const QString &what);
    void pair();
    void unpair();
    void sendTest();
    void updateSnippet();
    QJsonObject m_s;
    bool m_filling = false;
    QTimer m_poll;
    QLabel *m_banner, *m_pairState, *m_status, *m_testResult;
    QFrame *m_pairCard, *m_shareCard, *m_statusCard, *m_embedCard;
    QLineEdit *m_link;
    QPushButton *m_pair, *m_unpair, *m_test, *m_copy;
    QCheckBox *m_enabled, *m_camera, *m_lapse, *m_model;
    QSpinBox *m_statusInt, *m_cameraInt;
    QPlainTextEdit *m_snippet;
    QLineEdit *m_viewUrl;
};
