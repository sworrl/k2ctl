#include "settingspage.h"

#include <QCheckBox>
#include <QComboBox>
#include <QFormLayout>
#include <QHBoxLayout>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QPushButton>
#include <QScrollArea>
#include <QSpinBox>
#include <QVBoxLayout>

#include "client.h"
#include "theme.h"
#include "tray.h"
#include "util.h"

static QFrame *group(QWidget *parent, const QString &title, QVBoxLayout *into, QFormLayout **form) {
    into->addWidget(new Viz::MicroHeader(title, parent));
    auto *f = Viz::card(parent);
    *form = new QFormLayout(f);
    (*form)->setContentsMargins(20, 16, 20, 16);
    (*form)->setHorizontalSpacing(16);
    (*form)->setVerticalSpacing(10);
    (*form)->setLabelAlignment(Qt::AlignRight | Qt::AlignVCenter);
    (*form)->setFieldGrowthPolicy(QFormLayout::AllNonFixedFieldsGrow);
    (*form)->setFormAlignment(Qt::AlignLeft | Qt::AlignTop);
    f->setMaximumWidth(820);
    into->addWidget(f);
    into->addSpacing(8);
    return f;
}

template <typename W> static void addRow(QFormLayout *f, const QString &label, W *field) {
    auto *l = new QLabel(label);
    l->setMinimumWidth(120);
    l->setAlignment(Qt::AlignRight | Qt::AlignVCenter);
    f->addRow(l, field);
}

SettingsPage::SettingsPage(TrayApp *app, QWidget *parent) : Page(app, parent), m_s(app->settings()) {
    setWindowTitle("Settings");
    auto *outer = new QVBoxLayout(this);
    outer->setContentsMargins(0, 0, 0, 0);
    auto *scroll = new QScrollArea(this);
    scroll->setObjectName("k2Scroll");
    scroll->setWidgetResizable(true);
    scroll->setFrameShape(QFrame::NoFrame);
    auto *page = new QWidget(scroll);
    auto *lay = new QVBoxLayout(page);
    lay->setContentsMargins(24, 16, 24, 24);
    lay->setSpacing(8);
    scroll->setWidget(page);
    outer->addWidget(scroll);

    QFormLayout *f;
    group(page, "Printer", lay, &f);
    m_server = new QLineEdit(page);
    m_server->setPlaceholderText("http://192.168.13.215:8085");
    auto *srvRow = new QHBoxLayout;
    srvRow->addWidget(m_server, 1);
    m_check = new QPushButton("Check", page);
    srvRow->addWidget(m_check);
    addRow(f, "k2ctl URL:", srvRow);
    addRow(f, "", Viz::mutedLabel("The k2ctl on the printer (plain http on the LAN, no login). The dashboard lives at the same address.", page));

    group(page, "Polling", lay, &f);
    m_poll = new QSpinBox(page);
    m_poll->setRange(500, 60000);
    m_poll->setSingleStep(500);
    m_poll->setSuffix(" ms");
    m_poll->setMaximumWidth(160);
    addRow(f, "Status every:", m_poll);
    m_camera = new QSpinBox(page);
    m_camera->setRange(250, 30000);
    m_camera->setSingleStep(250);
    m_camera->setSuffix(" ms");
    m_camera->setMaximumWidth(160);
    addRow(f, "Camera still every:", m_camera);
    addRow(f, "", Viz::mutedLabel("k2ctl refreshes its own view twice a second; two seconds keeps the menu bar current without bothering the printer.", page));

    group(page, "General", lay, &f);
    m_notify = new QCheckBox("Notify when a print starts, finishes, pauses or faults", page);
    m_login = new QCheckBox("Open K2ctl at login", page);
    m_appearance = new QComboBox(page);
    m_appearance->addItem("Dark (the k2ctl palette)", "dark");
    m_appearance->addItem("Light (the same tokens, lifted)", "light");
    m_appearance->setMaximumWidth(300);
    addRow(f, "Notifications:", m_notify);
    addRow(f, "Login:", m_login);
    m_monoIcon = new QCheckBox("One-colour menu bar item (template; the colour ring is the default)", page);
    addRow(f, "Menu bar:", m_monoIcon);
    addRow(f, "", Viz::mutedLabel("The colour item fills a ring with k2ctl's spectrum as the print goes and badges the state; the template one is a plain nozzle the system tints.", page));
    addRow(f, "Appearance:", m_appearance);

    group(page, "Camera and estimator", lay, &f);
    m_mjpeg = new QLineEdit(page);
    m_mjpeg->setPlaceholderText("leave empty on a K2 (only K1-series printers stream MJPEG)");
    addRow(f, "MJPEG fallback:", m_mjpeg);
    m_slicer = new QLineEdit(page);
    m_slicer->setPlaceholderText("path to the Creality Print binary, for pricing an unsliced .3mf");
    addRow(f, "Creality Print:", m_slicer);

    m_status = new QLabel(page);
    m_status->setWordWrap(true);
    m_status->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_status->setMaximumWidth(820);
    lay->addWidget(m_status);
    auto *bbBox = new QWidget(page);
    bbBox->setMaximumWidth(820);
    auto *bb = new QHBoxLayout(bbBox);
    bb->setContentsMargins(0, 0, 0, 0);
    bb->addStretch(1);
    auto *revert = new QPushButton("Revert", page);
    m_save = new QPushButton("Check and Save", page);
    m_save->setObjectName("k2Primary");
    m_save->setDefault(true);
    m_save->setAutoDefault(true);
    bb->addWidget(revert);
    bb->addWidget(m_save);
    lay->addWidget(bbBox);
    lay->addStretch(1);
    connect(revert, &QPushButton::clicked, this, [this] {
        load(m_s);
        m_status->setText("Reverted to the saved settings.");
    });
    connect(m_save, &QPushButton::clicked, this, [this] { check(true); });
    connect(m_check, &QPushButton::clicked, this, [this] { check(false); });
    connect(m_server, &QLineEdit::returnPressed, this, [this] { check(true); });
    load(m_s);
}

void SettingsPage::load(const AppSettings &s) {
    m_s = s;
    m_server->setText(s.server);
    m_poll->setValue(s.pollMs);
    m_camera->setValue(s.cameraMs);
    m_notify->setChecked(s.notifications);
    m_login->setChecked(s.startAtLogin);
    m_monoIcon->setChecked(s.monochromeIcon);
    m_appearance->setCurrentIndex(qMax(0, m_appearance->findData(s.appearance)));
    m_mjpeg->setText(s.mjpeg);
    m_slicer->setText(s.slicer);
}

void SettingsPage::check(bool thenSave) {
    QString server = m_server->text().trimmed();
    while (server.endsWith('/')) server.chop(1);
    if (server.isEmpty()) {
        m_status->setText("The k2ctl URL is required (http://<printer-ip>:8085).");
        return;
    }
    m_save->setEnabled(false);
    m_check->setEnabled(false);
    m_status->setText("Checking " + server + "...");
    auto *api = new ApiClient(this);
    api->configure(server);
    api->get("/api/status", [this, api, thenSave](const QJsonValue &v, const QString &err, int) {
        m_save->setEnabled(true);
        m_check->setEnabled(true);
        if (!err.isEmpty()) {
            api->deleteLater();
            m_status->setText(QString("<span style='color:%1'>Could not reach k2ctl: %2</span>").arg(Viz::Theme::current().fail.name(), err.toHtmlEscaped()));
            return;
        }
        const QJsonObject st = v.toObject(), pr = st.value("printer").toObject();
        api->get("/api/version", [this, api, pr, st, thenSave](const QJsonValue &vv, const QString &, int) {
            api->deleteLater();
            const QString ver = vv.toObject().value("version").toString();
            m_status->setText(QString("<span style='color:%1'>Connected</span> to %2 (%3), k2ctl %4, %5.")
                                  .arg(Viz::Theme::current().ok.name(), pr.value("name").toString().toHtmlEscaped(), pr.value("model").toString().toHtmlEscaped(),
                                       ver.isEmpty() ? QString("?") : ver.toHtmlEscaped(), stateText(jobState(st)).toLower()));
            if (thenSave) save();
        }, this);
    }, this);
}

void SettingsPage::save() {
    AppSettings s = m_s;
    s.server = m_server->text().trimmed();
    s.pollMs = m_poll->value();
    s.cameraMs = m_camera->value();
    s.notifications = m_notify->isChecked();
    s.startAtLogin = m_login->isChecked();
    s.monochromeIcon = m_monoIcon->isChecked();
    s.appearance = m_appearance->currentData().toString();
    s.mjpeg = m_mjpeg->text().trimmed();
    s.slicer = m_slicer->text().trimmed();
    QString e;
    if (!s.save(&e)) {
        m_status->setText("Could not save: " + e);
        return;
    }
    const bool look = s.appearance != m_s.appearance;
    m_s = s;
    m_status->setText(m_status->text() + (look ? " Saved. The new appearance applies fully after K2ctl is opened again." : " Saved."));
    emit saved(s);
    if (look) Viz::setAppearance(s.appearance);
}
