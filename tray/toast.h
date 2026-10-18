#pragma once
#include <QPointer>
#include <QString>
#include <QTimer>
#include <QWidget>

class QLabel;
class QPropertyAnimation;

// A short non-blocking message at the bottom of a window (a result, a failed request) that fades
// out on its own; a click dismisses it. Questions that guard something (pause, cancel, unpair)
// stay modal dialogs; only news goes here.
class Toast : public QWidget {
    Q_OBJECT
public:
    enum Kind { Info, Success, Warning, Error };
    // Shows text over the window that holds anchor. Errors stay longer. Returns false when the
    // window is not on screen (the caller may notify another way).
    static bool show(QWidget *anchor, const QString &text, Kind kind = Info);

protected:
    void paintEvent(QPaintEvent *) override;
    void mouseReleaseEvent(QMouseEvent *) override;
    bool eventFilter(QObject *o, QEvent *e) override;

private:
    Toast(QWidget *window, const QString &text, Kind kind);
    void place();
    void dismiss();
    QString m_text;
    Kind m_kind;
    QTimer m_timer;
    QPropertyAnimation *m_fade = nullptr;
    QLabel *m_label;
};
