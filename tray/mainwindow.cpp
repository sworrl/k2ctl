#include "mainwindow.h"

#include <QAction>
#include <QApplication>
#include <QCloseEvent>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QListWidget>
#include <QPainter>
#include <QPainterPath>
#include <QStackedWidget>
#include <QToolButton>
#include <QVBoxLayout>

#include "aboutpage.h"
#include "camerapage.h"
#include "cfspage.h"
#include "costpage.h"
#include "macnative.h"
#include "modelpage.h"
#include "overview.h"
#include "sensorspage.h"
#include "settingspage.h"
#include "sharepage.h"
#include "symbols.h"
#include "theme.h"
#include "timelapsepage.h"
#include "tray.h"
#include "util.h"

namespace {
enum Role { KeyRole = Qt::UserRole, BadgeRole, SymbolRole, HeaderRole };

struct Section {
    const char *key, *name, *symbol, *subtitle;
};
const Section kSections[] = {
    {"overview", "Overview", "square.grid.2x2", "The print, the temperatures and the camera at a glance"},
    {"model", "Model", "cube", "The toolpath of the file being printed, drawn to where the print is"},
    {"timelapse", "Timelapse", "film", "The frames k2cam has kept so far, one per layer"},
    {"camera", "Camera", "camera", "Stills from the chamber camera"},
    {nullptr, "Printer", nullptr, nullptr},
    {"cfs", "CFS", "cfs", "The filament bays: what is loaded, and what to load"},
    {"costs", "Costs", "dollarsign.circle", "What every print cost, and what the next one will"},
    {"sensors", "Sensors", "waveform", "Every reading the printer reports"},
    {nullptr, "Elsewhere", nullptr, nullptr},
    {"share", "Share", "antenna.radiowaves", "Share the print's progress with a relay you host"},
    {nullptr, "", nullptr, nullptr},
    {"settings", "Settings", "gearshape", "The backend, polling, notifications and appearance"},
    {"about", "About", "info.circle", "K2ctl and the k2ctl it talks to"},
};
} // namespace

QStringList MainWindow::sectionKeys() {
    QStringList k;
    for (const Section &s : kSections)
        if (s.key) k << QString::fromLatin1(s.key);
    return k;
}

// ---- sidebar -----------------------------------------------------------------------------------

QSize SidebarDelegate::sizeHint(const QStyleOptionViewItem &opt, const QModelIndex &idx) const {
    if (idx.data(HeaderRole).toBool()) return QSize(opt.rect.width(), idx.data(Qt::DisplayRole).toString().isEmpty() ? 12 : 30);
    return QSize(opt.rect.width(), 30);
}

void SidebarDelegate::paint(QPainter *p, const QStyleOptionViewItem &opt, const QModelIndex &idx) const {
    const Viz::Theme t = Viz::Theme::current();
    p->save();
    p->setRenderHint(QPainter::Antialiasing);
    const QRect r = opt.rect;
    QFont f = opt.font;
    if (idx.data(HeaderRole).toBool()) {
        QFont mf = Viz::monoFont(10, true);
        mf.setLetterSpacing(QFont::AbsoluteSpacing, 1.4);
        p->setFont(mf);
        p->setPen(t.dim);
        p->drawText(r.adjusted(18, 0, -8, -5), Qt::AlignBottom | Qt::AlignLeft, idx.data(Qt::DisplayRole).toString().toUpper());
        p->restore();
        return;
    }
    const bool sel = opt.state & QStyle::State_Selected;
    const bool active = opt.state & QStyle::State_Active;
    const QRectF pill = QRectF(r).adjusted(10, 1, -10, -1);
    if (sel) {
        QPainterPath path;
        path.addRoundedRect(pill, 7, 7);
        QColor bg = t.accent;
        bg.setAlphaF(active ? (t.dark ? 0.16 : 0.14) : 0.09);
        p->fillPath(path, bg);
        p->setPen(QPen(QColor(t.accent.red(), t.accent.green(), t.accent.blue(), active ? 110 : 60), 1));
        p->drawPath(path);
        // the accent bar on the left, the dashboard's micro-header mark
        p->setPen(Qt::NoPen);
        p->setBrush(t.accent);
        p->drawRoundedRect(QRectF(pill.left() + 2, pill.center().y() - 6, 3, 12), 1.5, 1.5);
    } else if (opt.state & QStyle::State_MouseOver) {
        QPainterPath path;
        path.addRoundedRect(pill, 7, 7);
        p->fillPath(path, t.dark ? QColor(255, 255, 255, 12) : QColor(0, 0, 0, 10));
    }
    const QColor ink = sel ? t.ink : t.ink2;
    const QColor iconCol = sel ? t.accent : t.muted;
    Symbols::draw(*p, idx.data(SymbolRole).toString(), QRectF(pill.left() + 12, pill.center().y() - 8, 16, 16), iconCol);
    f.setPixelSize(13);
    f.setWeight(sel ? QFont::DemiBold : QFont::Normal);
    p->setFont(f);
    p->setPen(ink);
    QRectF text = pill.adjusted(38, 0, -8, 0);
    const QString badge = idx.data(BadgeRole).toString();
    if (!badge.isEmpty()) {
        QFont bf = Viz::monoFont(10, true);
        const QFontMetricsF bm(bf);
        const double bw = qMax(20.0, bm.horizontalAdvance(badge) + 12);
        const QRectF b(pill.right() - 6 - bw, pill.center().y() - 9, bw, 18);
        QPainterPath bp;
        bp.addRoundedRect(b, 9, 9);
        p->fillPath(bp, QColor(t.accent.red(), t.accent.green(), t.accent.blue(), t.dark ? 40 : 30));
        p->setFont(bf);
        p->setPen(t.accent);
        p->drawText(b, Qt::AlignCenter, badge);
        p->setFont(f);
        text.setRight(b.left() - 6);
    }
    p->setPen(ink);
    p->drawText(text, Qt::AlignVCenter | Qt::AlignLeft, QFontMetricsF(f).elidedText(idx.data(Qt::DisplayRole).toString(), Qt::ElideRight, text.width()));
    p->restore();
}

// ---- window ------------------------------------------------------------------------------------

static QToolButton *toolButton(QWidget *parent, const QString &symbol, const QString &tip) {
    auto *b = new QToolButton(parent);
    b->setIcon(Symbols::icon(symbol, Viz::Theme::current().ink2, 16));
    b->setIconSize(QSize(16, 16));
    b->setAutoRaise(true);
    b->setToolTip(tip);
    b->setAccessibleName(tip.section(" (", 0, 0));
    b->setProperty("k2Symbol", symbol);
    b->setFixedSize(32, 28);
    return b;
}

MainWindow::MainWindow(TrayApp *app) : QWidget(nullptr), m_app(app) {
    setWindowTitle("K2ctl");
    setObjectName("k2Page");
    resize(1280, 860);
    setMinimumSize(980, 640);
    auto *outer = new QHBoxLayout(this);
    outer->setContentsMargins(0, 0, 0, 0);
    outer->setSpacing(0);

    // sidebar
    auto *sideBox = new QFrame(this);
    sideBox->setObjectName("k2SidebarBox");
    sideBox->setFixedWidth(224);
    auto *sl = new QVBoxLayout(sideBox);
    sl->setContentsMargins(0, 10, 0, 12);
    sl->setSpacing(0);
    // the brand line: nozzle, name, the spectrum stripe under it
    auto *brand = new QWidget(sideBox);
    auto *bl = new QHBoxLayout(brand);
    bl->setContentsMargins(20, 4, 16, 10);
    bl->setSpacing(8);
    auto *bi = new QLabel(brand);
    bi->setPixmap(Symbols::pixmap("nozzle", Viz::Theme::current().accent, 18, devicePixelRatioF()));
    auto *bn = new QLabel("K2ctl", brand);
    QFont bf = bn->font();
    bf.setPixelSize(15);
    bf.setWeight(QFont::Bold);
    bn->setFont(bf);
    bl->addWidget(bi);
    bl->addWidget(bn);
    bl->addStretch(1);
    sl->addWidget(brand);
    auto *stripe = new QWidget(sideBox);
    stripe->setFixedHeight(2);
    {
        const Viz::Theme t = Viz::Theme::current();
        stripe->setStyleSheet(QString("background: qlineargradient(x1:0, y1:0, x2:1, y2:0, stop:0 %1, stop:0.25 %2, stop:0.5 %3, stop:0.75 %4, stop:1 %5);")
                                  .arg(t.spectrum[0].name(), t.spectrum[1].name(), t.spectrum[2].name(), t.spectrum[3].name(), t.spectrum[4].name()));
        stripe->setContentsMargins(0, 0, 0, 0);
    }
    auto *stripeRow = new QHBoxLayout;
    stripeRow->setContentsMargins(20, 0, 20, 6);
    stripeRow->addWidget(stripe);
    sl->addLayout(stripeRow);
    m_side = new QListWidget(sideBox);
    m_side->setObjectName("k2Sidebar");
    m_side->setItemDelegate(new SidebarDelegate(m_side));
    m_side->setFrameShape(QFrame::NoFrame);
    m_side->setMouseTracking(true);
    m_side->setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    m_side->setAccessibleName("Sections");
    for (const Section &s : kSections) {
        auto *it = new QListWidgetItem(QString::fromUtf8(s.name), m_side);
        if (!s.key) {
            it->setData(HeaderRole, true);
            it->setFlags(Qt::NoItemFlags);
            continue;
        }
        it->setData(KeyRole, QString::fromLatin1(s.key));
        it->setData(SymbolRole, QString::fromLatin1(s.symbol));
        it->setData(Qt::AccessibleTextRole, QString::fromUtf8(s.name));
    }
    sl->addWidget(m_side, 1);
    m_conn = new QLabel(sideBox);
    m_conn->setObjectName("k2Muted");
    m_conn->setWordWrap(true);
    m_conn->setContentsMargins(20, 6, 16, 0);
    m_conn->setFont(Viz::monoFont(10.5));
    sl->addWidget(m_conn);
    outer->addWidget(sideBox);

    // content: header and the sections
    auto *right = new QFrame(this);
    right->setObjectName("k2Page");
    auto *rl = new QVBoxLayout(right);
    rl->setContentsMargins(0, 0, 0, 0);
    rl->setSpacing(0);
    auto *header = new QFrame(right);
    header->setObjectName("k2Header");
    auto *hl = new QHBoxLayout(header);
    hl->setContentsMargins(24, 12, 16, 12);
    hl->setSpacing(4);
    auto *tcol = new QVBoxLayout;
    tcol->setSpacing(0);
    m_title = new QLabel(header);
    m_title->setObjectName("k2Title");
    m_title->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_subtitle = new QLabel(header);
    m_subtitle->setObjectName("k2Muted");
    tcol->addWidget(m_title);
    tcol->addWidget(m_subtitle);
    hl->addLayout(tcol, 1);
    m_browser = toolButton(header, "globe", "Open the dashboard in the browser");
    m_refresh = toolButton(header, "arrow.clockwise", "Refresh (⌘R)");
    hl->addWidget(m_browser);
    hl->addWidget(m_refresh);
    rl->addWidget(header);
    m_stack = new QStackedWidget(right);
    rl->addWidget(m_stack, 1);
    outer->addWidget(right, 1);

    connect(m_side, &QListWidget::currentItemChanged, this, [this](QListWidgetItem *it) {
        if (it && !it->data(KeyRole).toString().isEmpty()) showSection(it->data(KeyRole).toString());
    });
    connect(m_refresh, &QToolButton::clicked, this, &MainWindow::refreshCurrent);
    connect(m_browser, &QToolButton::clicked, m_app, &TrayApp::openDashboard);
    connect(app, &TrayApp::statusUpdated, this, &MainWindow::updateBadges);
    connect(app, &TrayApp::connectionChanged, this, &MainWindow::updateBadges);
    connect(app, &TrayApp::versionUpdated, this, &MainWindow::updateBadges);
    addShortcuts();
    showSection("overview");
    updateBadges();
}

void MainWindow::addShortcuts() {
    auto add = [this](const QKeySequence &k, std::function<void()> f) {
        auto *a = new QAction(this);
        a->setShortcut(k);
        a->setShortcutContext(Qt::WindowShortcut);
        connect(a, &QAction::triggered, this, f);
        addAction(a);
    };
    int n = 1;
    for (const Section &s : kSections) {
        if (!s.key) continue;
        const QString key = QString::fromLatin1(s.key);
        if (key == "settings" || key == "about" || n > 9) continue;
        add(QKeySequence(Qt::CTRL | Qt::Key(Qt::Key_0 + n++)), [this, key] { showSection(key); });
    }
    add(QKeySequence(Qt::CTRL | Qt::Key_Comma), [this] { showSection("settings"); });
    add(QKeySequence(Qt::CTRL | Qt::Key_R), [this] { refreshCurrent(); });
    add(QKeySequence(Qt::CTRL | Qt::Key_W), [this] { close(); });
    add(QKeySequence(Qt::CTRL | Qt::Key_Q), [this] { m_app->quit(); });
}

QWidget *MainWindow::page(const QString &key) {
    if (QWidget *w = m_pages.value(key)) return w;
    QWidget *w = nullptr;
    if (key == "overview") {
        auto *o = new OverviewPage(m_app, m_stack);
        connect(o, &OverviewPage::navigate, this, &MainWindow::showSection);
        w = o;
    } else if (key == "model") {
        w = new ModelPage(m_app, m_stack);
    } else if (key == "timelapse") {
        w = new TimelapsePage(m_app, m_stack);
    } else if (key == "camera") {
        w = new CameraPage(m_app, m_stack);
    } else if (key == "cfs") {
        w = new CfsPage(m_app, m_stack);
    } else if (key == "costs") {
        w = new CostPage(m_app, m_stack);
    } else if (key == "sensors") {
        w = new SensorsPage(m_app, m_stack);
    } else if (key == "share") {
        w = new SharePage(m_app, m_stack);
    } else if (key == "settings") {
        auto *s = new SettingsPage(m_app, m_stack);
        connect(s, &SettingsPage::saved, m_app, &TrayApp::settingsSaved);
        w = s;
    } else if (key == "about") {
        w = new AboutPage(m_app, m_stack);
    }
    if (!w) return nullptr;
    w->setProperty("k2Key", key);
    m_stack->addWidget(w);
    m_pages[key] = w;
    return w;
}

SettingsPage *MainWindow::settings() { return qobject_cast<SettingsPage *>(page("settings")); }

void MainWindow::showSection(const QString &key) {
    QWidget *w = page(key);
    if (!w) return;
    if (auto *old = qobject_cast<Page *>(m_pages.value(m_section)))
        if (old != w) old->setActive(false);
    m_section = key;
    if (key == "settings") settings()->load(m_app->settings());
    m_stack->setCurrentWidget(w);
    if (auto *pg = qobject_cast<Page *>(w)) pg->setActive(isVisible());
    for (int i = 0; i < m_side->count(); ++i) {
        if (m_side->item(i)->data(KeyRole).toString() == key && m_side->currentRow() != i) {
            m_side->blockSignals(true);
            m_side->setCurrentRow(i);
            m_side->blockSignals(false);
        }
    }
    updateHeader();
}

void MainWindow::updateHeader() {
    QString title, sub;
    for (const Section &s : kSections)
        if (s.key && m_section == QLatin1String(s.key)) {
            title = QString::fromUtf8(s.name);
            sub = QString::fromUtf8(s.subtitle);
        }
    m_title->setText(title);
    m_subtitle->setText(sub);
    setWindowTitle(title.isEmpty() ? QString("K2ctl") : "K2ctl: " + title);
}

void MainWindow::refreshCurrent() {
    m_app->poll();
    QWidget *w = m_pages.value(m_section);
    if (w && w->metaObject()->indexOfMethod("refresh()") >= 0) QMetaObject::invokeMethod(w, "refresh");
}

void MainWindow::updateBadges() {
    const Viz::Theme t = Viz::Theme::current();
    const QString st = m_app->state();
    const QJsonObject job = jobOf(m_app->status());
    for (int i = 0; i < m_side->count(); ++i) {
        QListWidgetItem *it = m_side->item(i);
        const QString k = it->data(KeyRole).toString();
        QString b;
        if (k == "overview" && st == "printing" && jobProgress(job) >= 0) b = QString("%1%").arg(int(jobProgress(job) * 100));
        if (k == "overview" && st == "paused") b = "paused";
        if (k == "sensors" && !m_app->status().value("errors").toArray().isEmpty()) b = QString::number(m_app->status().value("errors").toArray().size());
        it->setData(BadgeRole, b);
    }
    if (m_app->online()) {
        const QJsonObject pr = m_app->status().value("printer").toObject();
        QString who = pr.value("hostname").toString();
        if (who.isEmpty()) who = m_app->api()->baseUrl().host();
        const QString ver = m_app->version().value("version").toString();
        m_conn->setText(QString::fromUtf8("<span style='color:%1'>●</span> %2%3").arg(t.ok.name(), who.toHtmlEscaped(), ver.isEmpty() ? QString() : "<br>k2ctl " + ver.toHtmlEscaped()));
    } else {
        m_conn->setText(QString::fromUtf8("<span style='color:%1'>●</span> %2").arg(t.fail.name(), m_app->api()->configured() ? QString("Offline") : QString("Not set up")));
    }
    m_conn->setToolTip(m_app->online() ? m_app->api()->server() : m_app->lastError());
}

void MainWindow::present() {
    MacNative::setDockVisible(true);
    show();
    raise();
    activateWindow();
}

void MainWindow::showEvent(QShowEvent *e) {
    MacNative::setDockVisible(true);
    QWidget::showEvent(e);
    if (auto *pg = qobject_cast<Page *>(m_pages.value(m_section))) pg->setActive(true);
}

void MainWindow::hideEvent(QHideEvent *e) {
    QWidget::hideEvent(e);
    if (auto *pg = qobject_cast<Page *>(m_pages.value(m_section))) pg->setActive(false);
    MacNative::setDockVisible(false);
}

void MainWindow::closeEvent(QCloseEvent *e) {
    e->accept(); // hidden, not deleted: the pages stay
}
