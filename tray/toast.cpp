#include "toast.h"

#include <QEvent>
#include <QGraphicsOpacityEffect>
#include <QHBoxLayout>
#include <QLabel>
#include <QMouseEvent>
#include <QPainter>
#include <QPainterPath>
#include <QPropertyAnimation>

#include "symbols.h"
#include "theme.h"

static const char *kToastProp = "k2Toasts";

bool Toast::show(QWidget *anchor, const QString &text, Kind kind) {
    if (!anchor) return false;
    QWidget *win = anchor->window();
    if (!win || !win->isVisible()) return false;
    // one at a time per window: a newer message replaces the older one
    for (Toast *old : win->findChildren<Toast *>(QString(), Qt::FindDirectChildrenOnly)) old->deleteLater();
    auto *t = new Toast(win, text, kind);
    t->QWidget::show();
    t->raise();
    return true;
}

Toast::Toast(QWidget *window, const QString &text, Kind kind) : QWidget(window), m_text(text), m_kind(kind) {
    setAttribute(Qt::WA_TranslucentBackground);
    setCursor(Qt::PointingHandCursor);
    setAccessibleName(text);
    setProperty(kToastProp, true);
    auto *l = new QHBoxLayout(this);
    l->setContentsMargins(44, 10, 18, 10);
    m_label = new QLabel(text, this);
    m_label->setWordWrap(true);
    m_label->setTextFormat(Qt::PlainText);
    QFont f = m_label->font();
    f.setPixelSize(13);
    f.setWeight(QFont::Medium);
    m_label->setFont(f);
    m_label->setStyleSheet(QString("color: %1; background: transparent;").arg(Viz::Theme::current().ink.name()));
    l->addWidget(m_label);
    window->installEventFilter(this);
    place();

    auto *eff = new QGraphicsOpacityEffect(this);
    eff->setOpacity(0);
    setGraphicsEffect(eff);
    m_fade = new QPropertyAnimation(eff, "opacity", this);
    m_fade->setDuration(180);
    m_fade->setStartValue(0.0);
    m_fade->setEndValue(1.0);
    m_fade->start();

    m_timer.setSingleShot(true);
    connect(&m_timer, &QTimer::timeout, this, &Toast::dismiss);
    const int words = text.split(' ', Qt::SkipEmptyParts).size();
    m_timer.start(qBound(3500, 1500 + words * 280, 9000) + (kind == Error ? 3000 : 0));
}

void Toast::place() {
    QWidget *w = parentWidget();
    const int maxW = qMin(560, w->width() - 48);
    m_label->setMaximumWidth(maxW - 62);
    adjustSize();
    resize(qMin(width(), maxW), height());
    move((w->width() - width()) / 2, w->height() - height() - 24);
}

bool Toast::eventFilter(QObject *o, QEvent *e) {
    if (o == parentWidget() && e->type() == QEvent::Resize) place();
    return QWidget::eventFilter(o, e);
}

void Toast::dismiss() {
    if (!m_fade) return;
    m_fade->stop();
    m_fade->setStartValue(m_fade->currentValue().isValid() ? m_fade->currentValue() : QVariant(1.0));
    m_fade->setEndValue(0.0);
    m_fade->setDuration(260);
    connect(m_fade, &QPropertyAnimation::finished, this, &QObject::deleteLater);
    m_fade->start();
}

void Toast::mouseReleaseEvent(QMouseEvent *) { dismiss(); }

void Toast::paintEvent(QPaintEvent *) {
    const Viz::Theme t = Viz::Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    const QRectF r = QRectF(rect()).adjusted(0.5, 0.5, -0.5, -0.5);
    QPainterPath path;
    path.addRoundedRect(r, 12, 12);
    // a raised capsule on the elevated surface, with a hairline and a faint accent glow
    QColor bg = t.raised;
    bg.setAlpha(t.dark ? 246 : 250);
    p.fillPath(path, bg);
    QColor ic = m_kind == Error ? t.fail : m_kind == Warning ? t.warn : m_kind == Success ? t.ok : t.accent;
    p.setPen(QPen(QColor(ic.red(), ic.green(), ic.blue(), 120), 1));
    p.drawPath(path);
    const QString sym = m_kind == Error ? "xmark.circle" : m_kind == Warning ? "exclamationmark.triangle" : m_kind == Success ? "checkmark.circle" : "info.circle";
    Symbols::draw(p, sym, QRectF(16, height() / 2.0 - 9, 18, 18), ic);
}
