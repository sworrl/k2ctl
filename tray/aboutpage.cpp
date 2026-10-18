#include "aboutpage.h"

#include <QApplication>
#include <QClipboard>
#include <QDesktopServices>
#include <QHBoxLayout>
#include <QJsonObject>
#include <QLabel>
#include <QPushButton>
#include <QScrollArea>
#include <QSysInfo>
#include <QUrl>
#include <QVBoxLayout>

#include "appicon.h"
#include "theme.h"
#include "toast.h"
#include "tray.h"
#include "util.h"

AboutPage::AboutPage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("About");
    auto *outer = new QVBoxLayout(this);
    outer->setContentsMargins(0, 0, 0, 0);
    auto *scroll = new QScrollArea(this);
    scroll->setObjectName("k2Scroll");
    scroll->setWidgetResizable(true);
    scroll->setFrameShape(QFrame::NoFrame);
    auto *page = new QWidget(scroll);
    auto *lay = new QVBoxLayout(page);
    lay->setContentsMargins(24, 16, 24, 24);
    lay->setSpacing(14);
    scroll->setWidget(page);
    outer->addWidget(scroll);

    auto *hero = Viz::card(page);
    hero->setMaximumWidth(820);
    auto *hl = new QHBoxLayout(hero);
    hl->setContentsMargins(20, 18, 20, 18);
    hl->setSpacing(18);
    auto *icon = new QLabel(hero);
    // the real app icon, 72 pt, rendered at the screen's pixel ratio so it stays sharp on Retina
    const qreal dpr = icon->devicePixelRatioF();
    QPixmap art = AppIcon::appPixmap(qRound(72 * dpr));
    art.setDevicePixelRatio(dpr);
    icon->setPixmap(art);
    icon->setFixedSize(72, 72);
    hl->addWidget(icon, 0, Qt::AlignTop);
    auto *col = new QVBoxLayout;
    col->setSpacing(4);
    auto *name = new QLabel("K2ctl", hero);
    QFont nf = name->font();
    nf.setPixelSize(22);
    nf.setWeight(QFont::Bold);
    name->setFont(nf);
    col->addWidget(name);
    m_appLine = new QLabel(hero);
    m_appLine->setWordWrap(true);
    m_appLine->setTextInteractionFlags(Qt::TextSelectableByMouse);
    col->addWidget(m_appLine);
    col->addWidget(Viz::mutedLabel("The desktop and menu bar app for the Creality K2 through k2ctl: the print, the camera, the toolpath, the filament bays, the costs, the sensors, and a "
                                   "share feed, with the printer's controls one click away. Reads and writes the same JSON API as the dashboard. Made by sworrl.", hero));
    hl->addLayout(col, 1);
    lay->addWidget(hero);

    auto *bk = Viz::card(page);
    bk->setMaximumWidth(820);
    auto *bl = new QVBoxLayout(bk);
    bl->setContentsMargins(20, 16, 20, 18);
    bl->setSpacing(8);
    bl->addWidget(new Viz::MicroHeader("k2ctl on the printer", bk));
    m_backend = new QLabel(bk);
    m_backend->setWordWrap(true);
    m_backend->setTextInteractionFlags(Qt::TextSelectableByMouse | Qt::LinksAccessibleByMouse);
    m_backend->setOpenExternalLinks(true);
    bl->addWidget(m_backend);
    bl->addWidget(new Viz::MicroHeader("Printer", bk));
    m_printer = new QLabel(bk);
    m_printer->setWordWrap(true);
    m_printer->setTextInteractionFlags(Qt::TextSelectableByMouse);
    bl->addWidget(m_printer);
    auto *row = new QHBoxLayout;
    auto *dash = new QPushButton("Open the Dashboard", bk);
    auto *api = new QPushButton("Open /api/status", bk);
    auto *copy = new QPushButton("Copy Diagnostics", bk);
    row->addWidget(dash);
    row->addWidget(api);
    row->addWidget(copy);
    row->addStretch(1);
    bl->addLayout(row);
    lay->addWidget(bk);
    lay->addStretch(1);

    connect(dash, &QPushButton::clicked, m_app, &TrayApp::openDashboard);
    connect(api, &QPushButton::clicked, this, [this] { QDesktopServices::openUrl(m_app->api()->url("/api/status")); });
    connect(copy, &QPushButton::clicked, this, [this] {
        QApplication::clipboard()->setText(QString("K2ctl %1\nQt %2 on %3\nbackend %4\nk2ctl %5\nstate %6\n")
                                               .arg(QApplication::applicationVersion(), qVersion(), QSysInfo::prettyProductName(), m_app->api()->server(),
                                                    m_app->version().value("version").toString(), m_app->summary()));
        Toast::show(this, "Diagnostics copied.", Toast::Success);
    });
    connect(app, &TrayApp::statusUpdated, this, &AboutPage::refresh);
    connect(app, &TrayApp::versionUpdated, this, &AboutPage::refresh);
    connect(app, &TrayApp::connectionChanged, this, &AboutPage::refresh);
    refresh();
}

void AboutPage::refresh() {
    const Viz::Theme t = Viz::Theme::current();
    m_appLine->setText(QString("Version %1  ·  Qt %2  ·  %3").arg(QApplication::applicationVersion(), qVersion(), QSysInfo::prettyProductName()));
    const QString server = m_app->api()->server();
    const QString ver = m_app->version().value("version").toString();
    if (!m_app->api()->configured()) {
        m_backend->setText("No backend URL yet: set it in Settings.");
    } else if (m_app->online()) {
        m_backend->setText(QString("<a style='color:%1' href='%2'>%2</a><br>k2ctl %3<br><span style='color:%4'>%5</span>")
                               .arg(t.accent.name(), server.toHtmlEscaped(), ver.isEmpty() ? QString("(version not read yet)") : ver.toHtmlEscaped(), t.ok.name(), QString("connected")));
    } else {
        m_backend->setText(QString("%1<br><span style='color:%2'>offline: %3</span>").arg(server.toHtmlEscaped(), t.fail.name(), m_app->lastError().toHtmlEscaped()));
    }
    const QJsonObject pr = m_app->status().value("printer").toObject();
    if (pr.isEmpty()) {
        m_printer->setText("-");
        return;
    }
    QStringList l;
    l << QString("<b>%1</b> (%2)").arg(pr.value("name").toString().toHtmlEscaped(), pr.value("model").toString().toHtmlEscaped());
    l << "host " + pr.value("hostname").toString().toHtmlEscaped();
    if (!pr.value("klipper").toString().isEmpty()) l << "klipper " + pr.value("klipper").toString().toHtmlEscaped();
    for (const QString &part : pr.value("firmware").toString().split(';', Qt::SkipEmptyParts)) l << part.trimmed().toHtmlEscaped();
    m_printer->setText(l.join("<br>"));
}
