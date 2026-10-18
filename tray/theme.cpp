#include "theme.h"

#include <QApplication>
#include <QConicalGradient>
#include <QFontDatabase>
#include <QMessageBox>
#include <QPainter>
#include <QPainterPath>
#include <QPushButton>
#include <QSettings>
#include <QStyleFactory>
#include <QtMath>
#include <cmath>

#include "util.h"

namespace Viz {

static QString g_mode;

QString appearance() {
    if (!g_mode.isEmpty()) return g_mode;
    if (qEnvironmentVariableIsSet("K2CTL_THEME")) g_mode = qgetenv("K2CTL_THEME") == "light" ? "light" : "dark";
    else g_mode = QSettings("FalconTechnix", "K2ctl").value("appearance", "dark").toString() == "light" ? "light" : "dark";
    return g_mode;
}

void setAppearance(const QString &mode) {
    g_mode = mode == "light" ? "light" : "dark";
    applyPalette();
    installStyle();
}

// ---- theme --------------------------------------------------------------------------------

Theme Theme::current() {
    Theme t;
    t.dark = appearance() != "light";
    if (t.dark) {
        t.page = QColor("#05070d");
        t.deep = QColor("#03050a");
        t.surface = QColor("#0b1018");
        t.raised = QColor("#111826");
        t.input = QColor("#0d131d");
        t.panel3 = QColor("#182132");
        t.sidebar = t.deep;
        t.ink = QColor("#e6edf5");
        t.ink2 = QColor("#c3cfdd");
        t.muted = QColor("#8fa4ba");
        t.dim = QColor("#5d7188");
        t.grid = QColor("#243140");
        t.axis = QColor("#2f3f52");
        t.border = QColor(255, 255, 255, 23);
        t.border2 = QColor(255, 255, 255, 46);
        t.accent = QColor("#22d3ee");
        t.accentDim = QColor("#0e7490");
        t.ok = QColor("#34d399");
        t.warn = QColor("#fbbf24");
        t.fail = QColor("#f87171");
        t.info = QColor("#60a5fa");
        t.gold = QColor("#c9952e");
    } else {
        // the same tokens, lifted: paper instead of night, the accent deepened so it reads on white
        t.page = QColor("#f3f6fa");
        t.deep = QColor("#e8edf4");
        t.surface = QColor("#ffffff");
        t.raised = QColor("#f4f7fb");
        t.input = QColor("#ffffff");
        t.panel3 = QColor("#e2e9f2");
        t.sidebar = t.deep;
        t.ink = QColor("#0d1521");
        t.ink2 = QColor("#26354a");
        t.muted = QColor("#4d6075");
        t.dim = QColor("#7a8da3");
        t.grid = QColor("#d9e1ea");
        t.axis = QColor("#c5cfdb");
        t.border = QColor(0, 0, 0, 23);
        t.border2 = QColor(0, 0, 0, 46);
        t.accent = QColor("#0e7490");
        t.accentDim = QColor("#22d3ee");
        t.ok = QColor("#059669");
        t.warn = QColor("#b45309");
        t.fail = QColor("#dc2626");
        t.info = QColor("#2563eb");
        t.gold = QColor("#a37420");
    }
    t.nozzle = QColor("#f5476a");
    t.bed = QColor(t.dark ? "#d99a12" : "#b98300");
    t.chamber = QColor("#3b93ff");
    const char *spec[5] = {"#ff4d6d", "#ffb000", "#3ddc84", "#2b8cff", "#b56cff"};
    for (int i = 0; i < 5; ++i) t.spectrum[i] = QColor(spec[i]);
    t.done = t.ok;
    t.run = t.accent;
    t.pending = t.dim;
    t.glow = t.accent.lighter(t.dark ? 120 : 105);
    return t;
}

QColor Theme::stateColor(const QString &s) const {
    if (s == "printing" || s == "setup" || s == "resuming") return accent;
    if (s == "paused" || s == "pausing") return warn;
    if (s == "complete") return ok;
    if (s == "error" || s == "offline" || s == "cancelled" || s == "cancelling" || s == "klipper" || s == "fault") return fail;
    if (s == "heating") return nozzle;
    if (s == "cooling") return info;
    if (s == "busy") return spectrum[4];
    return muted;
}

QColor Theme::seriesColor(const QString &k) const {
    if (k == "nozzle") return nozzle;
    if (k == "bed") return bed;
    if (k == "chamber") return chamber;
    if (k == "cfs") return spectrum[4];
    return accent;
}

QString rgba(const QColor &c, double a) {
    return QString("rgba(%1,%2,%3,%4)").arg(c.red()).arg(c.green()).arg(c.blue()).arg(a < 0 ? c.alphaF() : a);
}

QFont monoFont(double px, bool bold) {
    QFont f = QFontDatabase::systemFont(QFontDatabase::FixedFont);
    for (const QString &fam : {QString("IBM Plex Mono"), QString("SF Mono"), QString("Menlo"), QString("JetBrains Mono"), QString("DejaVu Sans Mono")}) {
        if (QFontDatabase::families().contains(fam)) {
            f.setFamily(fam);
            break;
        }
    }
    f.setPixelSize(qMax(8, int(std::lround(px))));
    f.setWeight(bold ? QFont::Bold : QFont::Medium);
    return f;
}

// Fusion carries the palette everywhere (buttons, fields, tables, scroll bars, the window's own
// menus); the platform style would paint Apple's colours over the k2ctl ground.
void applyPalette() {
    const Theme t = Theme::current();
    QApplication::setStyle(QStyleFactory::create("Fusion"));
    QPalette p;
    p.setColor(QPalette::Window, t.page);
    p.setColor(QPalette::WindowText, t.ink);
    p.setColor(QPalette::Base, t.input);
    p.setColor(QPalette::AlternateBase, t.dark ? QColor("#0f1520") : QColor("#f6f8fb"));
    p.setColor(QPalette::Text, t.ink);
    p.setColor(QPalette::Button, t.raised);
    p.setColor(QPalette::ButtonText, t.ink);
    p.setColor(QPalette::BrightText, Qt::white);
    p.setColor(QPalette::ToolTipBase, t.raised);
    p.setColor(QPalette::ToolTipText, t.ink);
    p.setColor(QPalette::PlaceholderText, t.dim);
    p.setColor(QPalette::Highlight, t.accent);
    p.setColor(QPalette::HighlightedText, t.dark ? QColor("#03050a") : Qt::white);
#if QT_VERSION >= QT_VERSION_CHECK(6, 6, 0)
    p.setColor(QPalette::Accent, t.accent);
#endif
    p.setColor(QPalette::Link, t.accent);
    p.setColor(QPalette::Mid, t.grid);
    p.setColor(QPalette::Midlight, t.panel3);
    p.setColor(QPalette::Dark, t.axis);
    p.setColor(QPalette::Light, t.panel3);
    p.setColor(QPalette::Shadow, t.deep);
    p.setColor(QPalette::Disabled, QPalette::Text, t.dim);
    p.setColor(QPalette::Disabled, QPalette::ButtonText, t.dim);
    p.setColor(QPalette::Disabled, QPalette::WindowText, t.dim);
    p.setColor(QPalette::Disabled, QPalette::Base, t.surface);
    QApplication::setPalette(p);
}

// One style sheet for the whole app: the custom surfaces, and the few native widgets Fusion
// draws with heavy frames (fields, tables, headers) brought onto the hairline look.
void installStyle() {
    const Theme t = Theme::current();
    const QString line = rgba(t.border), line2 = rgba(t.border2);
    QString css = QString(
        "QWidget#k2Page, QFrame#k2Page { background: %1; border: none; }"
        "QScrollArea#k2Scroll, QScrollArea#k2Scroll > QWidget > QWidget { background: transparent; }"
        "QFrame#k2Card { background: %2; border: 1px solid %3; border-radius: 12px; }"
        "QFrame#k2Card[hover=\"true\"] { border: 1px solid %4; }"
        "QFrame#k2CardS { background: %2; border: 1px solid %3; border-radius: 9px; }"
        "QFrame#k2Tile { background: %5; border: 1px solid %3; border-radius: 9px; }"
        "QFrame#k2Tile[hover=\"true\"] { border: 1px solid %4; }"
        "QLabel#k2Muted { color: %6; }"
        "QLabel#k2Dim { color: %7; }"
        "QLabel#k2Ink2 { color: %8; }"
        "QLabel#k2Title { font-size: 22px; font-weight: 600; color: %9; }"
        "QLabel#k2Section { font-size: 13px; font-weight: 600; color: %9; }"
        "QLabel#k2Big { font-size: 26px; font-weight: 600; color: %9; }"
        "QLabel#k2Value { font-size: 17px; font-weight: 600; color: %9; }"
        "QLabel#k2EmptyTitle { font-size: 17px; font-weight: 600; color: %9; }"
        "QLabel#k2EmptyText { font-size: 13px; color: %6; }"
        "QFrame#k2Header { background: %1; border: none; border-bottom: 1px solid %3; }"
        "QFrame#k2Banner { background: %10; border: 1px solid %11; border-radius: 9px; }"
        "QFrame#k2BannerBad { background: %12; border: 1px solid %13; border-radius: 9px; }"
        "QListWidget#k2Sidebar { background: transparent; border: none; outline: 0; }"
        "QFrame#k2SidebarBox { background: %14; border: none; border-right: 1px solid %3; }"
        "QFrame#k2Header QToolButton { border: none; border-radius: 6px; background: transparent; }"
        "QFrame#k2Header QToolButton:hover { background: %15; }"
        "QFrame#k2Header QToolButton:pressed { background: %16; }"
        "QToolButton#k2Link { border: none; color: %17; padding: 2px 4px; }"
        "QToolButton#k2Link:hover { text-decoration: underline; }"
        "QToolButton#k2Segment { padding: 3px 12px; border: 1px solid %3; background: %2; color: %9; }"
        "QToolButton#k2Segment:checked { background: %17; color: %18; border-color: %17; }"
        "QToolButton#k2Segment[seg=\"first\"] { border-top-left-radius: 6px; border-bottom-left-radius: 6px; }"
        "QToolButton#k2Segment[seg=\"last\"] { border-top-right-radius: 6px; border-bottom-right-radius: 6px; }"
        "QToolButton#k2Segment[seg=\"only\"] { border-radius: 6px; }"
        "QPushButton#k2Primary { background: %17; color: %18; border: 1px solid %17; border-radius: 7px; padding: 5px 14px; font-weight: 600; }"
        "QPushButton#k2Primary:hover { background: %19; }"
        "QPushButton#k2Primary:disabled { background: %5; color: %7; border-color: %3; }"
        "QPushButton#k2Danger { color: %20; border: 1px solid %20; border-radius: 7px; padding: 5px 14px; background: transparent; }"
        "QPushButton#k2Danger:hover { background: %12; }"
        "QPushButton { border: 1px solid %21; border-radius: 7px; padding: 5px 14px; background: %5; color: %9; }"
        "QPushButton:hover { border-color: %4; }"
        "QPushButton:pressed { background: %22; }"
        "QPushButton:disabled { color: %7; border-color: %3; }"
        "QLineEdit, QComboBox, QPlainTextEdit, QTextEdit { background: %23; border: 1px solid %21; border-radius: 7px; padding: 4px 8px; color: %9; selection-background-color: %17; }"
        "QLineEdit:focus, QComboBox:focus, QPlainTextEdit:focus { border-color: %17; }"
        "QComboBox::drop-down { border: none; width: 22px; }"
        "QComboBox QAbstractItemView { background: %5; border: 1px solid %21; selection-background-color: %22; color: %9; }"
        "QTreeView, QTableView, QListView { background: %2; alternate-background-color: %24; border: 1px solid %3; border-radius: 9px; color: %9; selection-background-color: %22; selection-color: %9; outline: 0; }"
        "QTreeView::item, QTableView::item { padding: 2px 4px; }"
        "QHeaderView::section { background: %5; color: %6; border: none; border-bottom: 1px solid %3; border-right: 1px solid %3; padding: 5px 8px; font-size: 11px; font-weight: 600; text-transform: uppercase; }"
        "QTreeView::branch { background: transparent; }"
        "QScrollBar:vertical { background: transparent; width: 10px; margin: 2px; }"
        "QScrollBar::handle:vertical { background: %22; border-radius: 4px; min-height: 24px; }"
        "QScrollBar::handle:vertical:hover { background: %21; }"
        "QScrollBar::add-line:vertical, QScrollBar::sub-line:vertical { height: 0; }"
        "QScrollBar:horizontal { background: transparent; height: 10px; margin: 2px; }"
        "QScrollBar::handle:horizontal { background: %22; border-radius: 4px; min-width: 24px; }"
        "QScrollBar::add-line:horizontal, QScrollBar::sub-line:horizontal { width: 0; }"
        "QCheckBox::indicator, QRadioButton::indicator { width: 15px; height: 15px; }"
        "QToolTip { background: %5; color: %9; border: 1px solid %21; padding: 4px 6px; }"
        "QSlider::groove:horizontal { height: 4px; background: %25; border-radius: 2px; }"
        "QSlider::handle:horizontal { background: %17; width: 14px; height: 14px; margin: -5px 0; border-radius: 7px; }"
        "QSlider::sub-page:horizontal { background: %17; border-radius: 2px; }"
        "QProgressBar { background: %25; border: none; border-radius: 3px; height: 6px; text-align: center; color: transparent; }"
        "QProgressBar::chunk { background: %17; border-radius: 3px; }"
        "QMenu { background: %5; border: 1px solid %21; padding: 4px; }"
        "QMenu::item { padding: 5px 24px 5px 12px; border-radius: 5px; }"
        "QMenu::item:selected { background: %22; }"
        "QMenu::separator { height: 1px; background: %3; margin: 4px 8px; }"
        "QGroupBox { font-weight: 600; border: 1px solid %3; border-radius: 9px; margin-top: 10px; padding-top: 8px; }"
        "QGroupBox::title { subcontrol-origin: margin; left: 10px; padding: 0 4px; color: %6; }"
        "QTabBar::tab { background: transparent; color: %6; padding: 6px 14px; border-bottom: 2px solid transparent; }"
        "QTabBar::tab:selected { color: %9; border-bottom: 2px solid %17; }"
        "QTabWidget::pane { border: none; }")
                      .arg(t.page.name(), t.surface.name(), line, rgba(t.accent, 0.6), t.raised.name(), t.muted.name(), t.dim.name(), t.ink2.name(), t.ink.name())
                      .arg(rgba(t.warn, t.dark ? 0.14 : 0.10), rgba(t.warn, 0.45), rgba(t.fail, t.dark ? 0.14 : 0.10), rgba(t.fail, 0.45), t.sidebar.name(),
                           rgba(t.ink, 0.08), rgba(t.ink, 0.16), t.accent.name(), t.dark ? QString("#03050a") : QString("#ffffff"), t.accent.lighter(t.dark ? 112 : 125).name())
                      .arg(t.fail.name(), line2, t.panel3.name(), t.input.name(), t.dark ? QString("#0e141e") : QString("#f7f9fc"), t.grid.name());
    qApp->setStyleSheet(css);
}

QString fmtCount(double v) {
    if (v >= 1e6) return QString::number(v / 1e6, 'f', 1) + "M";
    if (v >= 1e4) return QString::number(v / 1e3, 'f', 0) + "K";
    if (v >= 1e3) return QString::number(v / 1e3, 'f', 1) + "K";
    return QString::number(qint64(std::llround(v)));
}

static QFont vfont(const QWidget *w, double px, bool bold = false) {
    QFont f = w ? w->font() : QApplication::font();
    f.setPixelSize(qMax(8, int(std::lround(px))));
    f.setBold(bold);
    if (bold) f.setWeight(QFont::DemiBold);
    return f;
}

// ---- micro header ------------------------------------------------------------------------

MicroHeader::MicroHeader(const QString &text, QWidget *parent, const QString &aside) : QWidget(parent), m_text(text), m_aside(aside) {
    setSizePolicy(QSizePolicy::Expanding, QSizePolicy::Fixed);
    setAccessibleName(text);
}

void MicroHeader::setText(const QString &t) {
    m_text = t;
    update();
}
void MicroHeader::setAside(const QString &t) {
    m_aside = t;
    update();
}

QSize MicroHeader::sizeHint() const { return QSize(120, 18); }

void MicroHeader::paintEvent(QPaintEvent *) {
    const Theme t = Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    // the cyan bar with its glow
    QColor g = t.accent;
    g.setAlphaF(0.35);
    p.setPen(Qt::NoPen);
    p.setBrush(g);
    p.drawRoundedRect(QRectF(-1, height() / 2.0 - 7, 5, 14), 2.5, 2.5);
    p.setBrush(t.accent);
    p.drawRoundedRect(QRectF(0, height() / 2.0 - 5, 3, 10), 1.5, 1.5);
    QFont f = monoFont(10.5, true);
    f.setLetterSpacing(QFont::AbsoluteSpacing, 1.6);
    p.setFont(f);
    p.setPen(t.dim);
    const QString up = m_text.toUpper();
    p.drawText(QRectF(11, 0, width() - 11, height()), Qt::AlignVCenter | Qt::AlignLeft, up);
    if (!m_aside.isEmpty()) {
        QFont af = monoFont(11);
        p.setFont(af);
        p.setPen(t.dim);
        const double used = QFontMetricsF(f).horizontalAdvance(up) + 24;
        p.drawText(QRectF(11 + used, 0, width() - 11 - used, height()), Qt::AlignVCenter | Qt::AlignRight,
                   QFontMetricsF(af).elidedText(m_aside, Qt::ElideRight, width() - 11 - used));
    }
}

QFrame *card(QWidget *parent, int radius) {
    auto *f = new QFrame(parent);
    f->setObjectName(radius >= 12 ? "k2Card" : "k2CardS");
    return f;
}

void pill(QLabel *l, const QString &text, const QColor &c, bool solid) {
    const Theme t = Theme::current();
    QColor bg = c;
    bg.setAlphaF(solid ? 1.0 : (t.dark ? 0.14 : 0.12));
    l->setText(text.toUpper());
    QFont f = monoFont(10, true);
    f.setLetterSpacing(QFont::AbsoluteSpacing, 1.2);
    l->setFont(f);
    l->setStyleSheet(QString("QLabel { color: %1; background: %2; border: 1px solid %3; border-radius: 9px; padding: 2px 9px; }")
                         .arg(solid ? (t.dark ? QString("#03050a") : QString("white")) : c.name(), rgba(bg), rgba(c, solid ? 1.0 : 0.55)));
    l->setAccessibleName(text);
}

QLabel *sectionTitle(const QString &t, QWidget *p) {
    auto *l = new QLabel(t, p);
    l->setObjectName("k2Section");
    return l;
}

QLabel *mutedLabel(const QString &t, QWidget *p, bool wrap) {
    auto *l = new QLabel(t, p);
    l->setObjectName("k2Muted");
    l->setWordWrap(wrap);
    return l;
}

void tipBox(QPainter &p, const QWidget *w, const QPointF &anchor, const QString &text, const Theme &t) {
    const QFont f = vfont(w, 11);
    p.setFont(f);
    const QFontMetricsF fm(f);
    const QStringList lines = text.split('\n');
    double tw = 0;
    for (const QString &l : lines) tw = qMax(tw, fm.horizontalAdvance(l));
    QRectF r(anchor.x() + 10, anchor.y() - 10 - lines.size() * fm.height(), tw + 14, lines.size() * fm.height() + 10);
    if (r.right() > w->width() - 2) r.moveRight(anchor.x() - 10);
    if (r.top() < 2) r.moveTop(anchor.y() + 10);
    if (r.bottom() > w->height() - 2) r.moveBottom(w->height() - 2);
    p.setPen(Qt::NoPen);
    p.setBrush(t.raised);
    p.drawRoundedRect(r, 6, 6);
    p.setPen(QPen(t.border2, 1));
    p.setBrush(Qt::NoBrush);
    p.drawRoundedRect(r, 6, 6);
    p.setPen(t.ink);
    double y = r.top() + 5 + fm.ascent();
    for (const QString &l : lines) {
        p.drawText(QPointF(r.left() + 7, y), l);
        y += fm.height();
    }
}

// ---- progress ring ------------------------------------------------------------------------

ProgressRing::ProgressRing(QWidget *parent, int diameter) : QWidget(parent), m_d(diameter) {
    setSizePolicy(QSizePolicy::Fixed, QSizePolicy::Fixed);
    setFixedSize(diameter, diameter);
    m_anim.setDuration(700);
    m_anim.setEasingCurve(QEasingCurve::OutCubic);
    connect(&m_anim, &QVariantAnimation::valueChanged, this, [this](const QVariant &v) {
        m_shown = v.toDouble();
        update();
    });
    m_spin.setStartValue(0.0);
    m_spin.setEndValue(1.0);
    m_spin.setDuration(1600);
    m_spin.setLoopCount(-1);
    connect(&m_spin, &QVariantAnimation::valueChanged, this, [this](const QVariant &v) {
        m_spinPhase = v.toDouble();
        update();
    });
}

void ProgressRing::setData(double progress, const QString &state, const QString &center, const QString &l1, const QString &l2) {
    m_state = state;
    m_center = center;
    m_l1 = l1;
    m_l2 = l2;
    const bool active = state == "printing" || state == "paused";
    if (progress >= 0) {
        m_spin.stop();
        if (std::abs(progress - m_target) > 1e-4) {
            const double from = m_target < 0 ? 0 : m_shown;
            m_target = progress;
            m_anim.stop();
            m_anim.setStartValue(from);
            m_anim.setEndValue(progress);
            m_anim.start();
        }
    } else {
        m_target = -1;
        m_anim.stop();
        if (active && state != "paused") {
            if (m_spin.state() != QAbstractAnimation::Running) m_spin.start();
        } else {
            m_spin.stop();
        }
    }
    setAccessibleName(center + (l1.isEmpty() ? QString() : ", " + l1));
    update();
}

void ProgressRing::paintEvent(QPaintEvent *) {
    const Theme t = Theme::current();
    QPainter p(this);
    p.setRenderHint(QPainter::Antialiasing);
    const double d = qMin(width(), height());
    const double th = qMax(4.0, d * 0.072);
    const QRectF r((width() - d) / 2 + th, (height() - d) / 2 + th, d - 2 * th, d - 2 * th);
    const QPointF c = r.center();
    const double rad = r.width() / 2;

    p.setPen(QPen(t.grid, th, Qt::SolidLine, Qt::RoundCap));
    p.setBrush(Qt::NoBrush);
    p.drawEllipse(r);

    QColor col = t.stateColor(m_state);
    if (m_state == "standby" || m_state.isEmpty()) col = t.dim;
    if (m_state == "paused") col.setAlphaF(0.7);

    if (m_target >= 0) {
        const double v = qBound(0.0, m_shown, 1.0);
        const int span = -int(std::lround(v * 360 * 16));
        QColor g = t.glow;
        g.setAlpha(t.dark ? 44 : 30);
        if (m_state != "printing") {
            g = col;
            g.setAlpha(36);
        }
        p.setPen(QPen(g, th * 2.2, Qt::SolidLine, Qt::RoundCap));
        p.drawArc(r, 90 * 16, span);
        QConicalGradient grad(c, 90);
        QColor lite = col.lighter(t.dark ? 125 : 112);
        grad.setColorAt(0.0, col);
        grad.setColorAt(qMax(0.001, 1.0 - v), lite);
        grad.setColorAt(1.0, col);
        p.setPen(QPen(QBrush(grad), th, Qt::SolidLine, Qt::RoundCap));
        if (v > 0.001) p.drawArc(r, 90 * 16, span);
        if (v > 0.001 && v < 0.999) {
            const double a = qDegreesToRadians(90.0 - v * 360.0);
            const QPointF head(c.x() + rad * std::cos(a), c.y() - rad * std::sin(a));
            p.setPen(QPen(t.surface, 2));
            p.setBrush(m_state == "paused" ? t.surface : lite);
            p.drawEllipse(head, th * 0.62, th * 0.62);
        }
    } else if (m_spin.state() == QAbstractAnimation::Running) {
        QColor g = col;
        g.setAlpha(150);
        p.setPen(QPen(g, th, Qt::SolidLine, Qt::RoundCap));
        p.drawArc(r, int((90 - m_spinPhase * 360) * 16), -70 * 16);
    }

    p.setPen(t.ink);
    QFont big = monoFont(d * 0.2, true);
    p.setFont(big);
    const QFontMetricsF fb(big);
    const QFont small = vfont(this, qMax(10.0, d * 0.072));
    const QFontMetricsF fs(small);
    const double blockH = fb.height() + (m_l1.isEmpty() ? 0 : fs.height()) + (m_l2.isEmpty() ? 0 : fs.height());
    double y = c.y() - blockH / 2 + fb.ascent();
    const double maxW = rad * 1.6;
    p.drawText(QRectF(c.x() - maxW / 2, y - fb.ascent(), maxW, fb.height()), Qt::AlignCenter, fb.elidedText(m_center, Qt::ElideRight, maxW));
    y += fb.descent();
    p.setFont(small);
    if (!m_l1.isEmpty()) {
        p.setPen(t.ink2);
        p.drawText(QRectF(c.x() - maxW / 2, y, maxW, fs.height()), Qt::AlignCenter, fs.elidedText(m_l1, Qt::ElideRight, maxW));
        y += fs.height();
    }
    if (!m_l2.isEmpty()) {
        p.setPen(t.muted);
        p.drawText(QRectF(c.x() - maxW / 2, y, maxW, fs.height()), Qt::AlignCenter, fs.elidedText(m_l2, Qt::ElideRight, maxW));
    }
}

// ---- dialogs and swatches ----------------------------------------------------------------

bool confirmControl(QWidget *parent, const QString &title, const QString &text, const QString &go, const QString &keep) {
    QMessageBox box(parent);
    box.setIcon(QMessageBox::Warning);
    box.setWindowTitle(title);
    box.setText("<b>" + title.toHtmlEscaped() + "</b>");
    box.setInformativeText(text);
    QPushButton *goB = box.addButton(go, QMessageBox::DestructiveRole);
    QPushButton *keepB = box.addButton(keep, QMessageBox::RejectRole);
    box.setDefaultButton(keepB);
    box.setEscapeButton(keepB);
    box.exec();
    return box.clickedButton() == goB;
}

QPixmap swatch(const QStringList &colors, int w, int h, qreal dpr, int radius) {
    const Theme t = Theme::current();
    QPixmap pm(QSize(w, h) * dpr);
    pm.setDevicePixelRatio(dpr);
    pm.fill(Qt::transparent);
    QPainter p(&pm);
    p.setRenderHint(QPainter::Antialiasing);
    const QRectF r(0.5, 0.5, w - 1, h - 1);
    if (colors.isEmpty()) {
        // an empty bay: a dashed outline
        p.setPen(QPen(t.dim, 1, Qt::DashLine));
        p.setBrush(Qt::NoBrush);
        p.drawRoundedRect(r, radius, radius);
        return pm;
    }
    if (colors.size() == 1) {
        p.setBrush(QColor(colors[0]));
    } else {
        QLinearGradient g(r.topLeft(), r.topRight());
        for (int i = 0; i < colors.size(); ++i) g.setColorAt(double(i) / (colors.size() - 1), QColor(colors[i]));
        p.setBrush(g);
    }
    p.setPen(QPen(t.border2, 1));
    p.drawRoundedRect(r, radius, radius);
    return pm;
}

} // namespace Viz
