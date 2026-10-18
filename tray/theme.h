#pragma once
#include <QColor>
#include <QFrame>
#include <QJsonObject>
#include <QLabel>
#include <QStringList>
#include <QVariantAnimation>
#include <QWidget>

class QPainter;

// The look of K2ctl: the k2ctl palette (near-black blue ground, hairline borders, one cyan
// accent, uppercase mono micro-headers with a cyan bar) applied to HioneBuild's layout and
// components. Dark by design; the light variant is a lighter reading of the same tokens.
// State is never colour alone: every pill and badge has words.
namespace Viz {

struct Theme {
    bool dark = true;
    // page: content background; deep: the sidebar; surface: cards; raised: tiles inside cards;
    // input: fields; panel3: hover and pressed surfaces
    QColor page, deep, surface, raised, input, panel3, sidebar;
    QColor ink, ink2, muted, dim, grid, axis, border, border2;
    QColor accent, accentDim, ok, warn, fail, info, gold;
    QColor nozzle, bed, chamber;
    QColor spectrum[5];
    // aliases the shared widgets use
    QColor done, run, pending, glow;
    static Theme current();
    // the colour of a print state word (printing, paused, complete, error, offline, standby)
    QColor stateColor(const QString &state) const;
    // a cfs/temperature series colour by key (nozzle, bed, chamber, cfs)
    QColor seriesColor(const QString &key) const;
};

// Fusion with the theme's palette for the whole app, then the style sheet for the custom
// surfaces. Installed once and again when the appearance setting changes.
void applyPalette();
void installStyle();
// "dark" (default) or "light"; K2CTL_THEME overrides the setting for one run.
void setAppearance(const QString &mode);
QString appearance();

QString fmtCount(double v);
QString rgba(const QColor &c, double a = -1);
// the mono font for micro-headers and numbers
QFont monoFont(double px, bool bold = false);

// Uppercase mono micro-header with the cyan bar: "NOZZLE", "JOB", "LEDGER".
class MicroHeader : public QWidget {
    Q_OBJECT
public:
    explicit MicroHeader(const QString &text, QWidget *parent = nullptr, const QString &aside = QString());
    void setText(const QString &t);
    void setAside(const QString &t);
    QSize sizeHint() const override;
    QSize minimumSizeHint() const override { return sizeHint(); }

protected:
    void paintEvent(QPaintEvent *) override;

private:
    QString m_text, m_aside;
};

// A card: surface, hairline border, radius 12.
QFrame *card(QWidget *parent, int radius = 12);
// A label styled as a state pill ("PRINTING" in accent, "PAUSED" in warn ...).
void pill(QLabel *l, const QString &text, const QColor &c, bool solid = false);
// Section title (13 px, 600) for groups of cards.
QLabel *sectionTitle(const QString &t, QWidget *parent);
// Muted helper text.
QLabel *mutedLabel(const QString &t, QWidget *parent, bool wrap = true);
// A small text box next to a point, for hover readouts on charts.
void tipBox(QPainter &p, const QWidget *w, const QPointF &anchor, const QString &text, const Theme &t);

// Big ring: progress with text in the middle. Animates between values; spins an open arc
// when the job runs with no estimate.
class ProgressRing : public QWidget {
    Q_OBJECT
public:
    explicit ProgressRing(QWidget *parent = nullptr, int diameter = 220);
    // progress < 0: unknown. state: print state word.
    void setData(double progress, const QString &state, const QString &center, const QString &line1, const QString &line2);
    QSize sizeHint() const override { return QSize(m_d, m_d); }
    QSize minimumSizeHint() const override { return QSize(m_d * 3 / 4, m_d * 3 / 4); }

protected:
    void paintEvent(QPaintEvent *) override;

private:
    int m_d;
    double m_target = -1, m_shown = 0;
    QString m_state, m_center, m_l1, m_l2;
    QVariantAnimation m_anim, m_spin;
    double m_spinPhase = 0;
};

// Asks before a control action on the printer. The safe button is the default, so Enter or
// Escape never pauses or cancels. action: pause, resume, cancel, unpair, light-off ...
bool confirmControl(QWidget *parent, const QString &title, const QString &text, const QString &go, const QString &keep = QString("Keep printing"));

// A swatch pixmap for a spool: one colour, or a gradient across a rainbow list.
QPixmap swatch(const QStringList &colors, int w, int h, qreal dpr, int radius = 4);

} // namespace Viz
