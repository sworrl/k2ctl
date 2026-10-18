#include "sharepage.h"

#include <QApplication>
#include <QCheckBox>
#include <QClipboard>
#include <QFormLayout>
#include <QHBoxLayout>
#include <QLabel>
#include <QLineEdit>
#include <QPlainTextEdit>
#include <QPushButton>
#include <QScrollArea>
#include <QSpinBox>
#include <QVBoxLayout>

#include "symbols.h"
#include "theme.h"
#include "toast.h"
#include "tray.h"
#include "util.h"

static QFrame *cardWith(QWidget *parent, const QString &header, QVBoxLayout *into, QVBoxLayout **body, const QString &aside = QString()) {
    QFrame *f = Viz::card(parent);
    f->setMaximumWidth(860);
    auto *l = new QVBoxLayout(f);
    l->setContentsMargins(18, 14, 18, 16);
    l->setSpacing(10);
    l->addWidget(new Viz::MicroHeader(header, f, aside));
    *body = l;
    into->addWidget(f);
    return f;
}

SharePage::SharePage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("Share");
    const Viz::Theme t = Viz::Theme::current();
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

    m_banner = new QLabel(page);
    m_banner->setObjectName("k2Muted");
    m_banner->setWordWrap(true);
    m_banner->setMaximumWidth(860);
    m_banner->hide();
    lay->addWidget(m_banner);
    lay->addWidget(Viz::mutedLabel("A one-way feed from the printer to a small relay you host (k2share), and a widget for your website: the model growing, the camera picture, "
                                   "the timelapse so far, progress and time left. Nothing personal leaves the LAN and nothing can come back.", page));

    QVBoxLayout *b;
    m_pairCard = cardWith(page, "Pairing", lay, &b);
    m_pairState = new QLabel(m_pairCard);
    m_pairState->setWordWrap(true);
    m_pairState->setTextInteractionFlags(Qt::TextSelectableByMouse);
    b->addWidget(m_pairState);
    auto *pr = new QHBoxLayout;
    m_link = new QLineEdit(m_pairCard);
    m_link->setPlaceholderText("k2share2://status.example.com:8787/c_...#K_...   (from `k2share channel new` on the relay)");
    m_link->setFont(Viz::monoFont(12));
    m_pair = new QPushButton("Pair", m_pairCard);
    m_pair->setObjectName("k2Primary");
    m_unpair = new QPushButton("Unpair...", m_pairCard);
    m_unpair->setObjectName("k2Danger");
    pr->addWidget(m_link, 1);
    pr->addWidget(m_pair);
    pr->addWidget(m_unpair);
    pr->addStretch(0);
    b->addLayout(pr);
    b->addWidget(Viz::mutedLabel("The link carries the relay's feed address, the channel id and the channel key. k2ctl keeps the key on the printer (share.json, 0600) and never shows it again; "
                                 "the printer's own Ed25519 key signs every message, so a relay cannot forge one.", m_pairCard));

    m_shareCard = cardWith(page, "What goes out", lay, &b);
    m_enabled = new QCheckBox("Share my print status", m_shareCard);
    QFont ef = m_enabled->font();
    ef.setWeight(QFont::DemiBold);
    m_enabled->setFont(ef);
    b->addWidget(m_enabled);
    m_model = new QCheckBox("The model (the toolpath, once per job; the widget draws it to the current progress)", m_shareCard);
    m_lapse = new QCheckBox("The timelapse frames as they appear", m_shareCard);
    m_camera = new QCheckBox("Camera pictures (the room behind the printer too: off until you turn it on)", m_shareCard);
    b->addWidget(m_model);
    b->addWidget(m_lapse);
    b->addWidget(m_camera);
    auto *form = new QFormLayout;
    form->setHorizontalSpacing(14);
    form->setVerticalSpacing(8);
    m_statusInt = new QSpinBox(m_shareCard);
    m_statusInt->setRange(1, 60);
    m_statusInt->setSuffix(" s while printing (idle: 10x)");
    m_statusInt->setMaximumWidth(300);
    m_cameraInt = new QSpinBox(m_shareCard);
    m_cameraInt->setRange(5, 600);
    m_cameraInt->setSuffix(" s");
    m_cameraInt->setMaximumWidth(300);
    form->addRow("Status every", m_statusInt);
    form->addRow("Camera every", m_cameraInt);
    b->addLayout(form);
    b->addWidget(Viz::mutedLabel("Published: state, progress, layer, elapsed and time left, rounded temperatures, filament types and colours, the model's size. "
                                 "Never: file names, the printer's name or address, costs, CFS slot names, positions, error text.", m_shareCard));

    m_statusCard = cardWith(page, "Feed", lay, &b, "refreshed every 5 s");
    m_status = new QLabel(m_statusCard);
    m_status->setFont(Viz::monoFont(12));
    m_status->setWordWrap(true);
    m_status->setTextInteractionFlags(Qt::TextSelectableByMouse);
    b->addWidget(m_status);
    auto *tr = new QHBoxLayout;
    m_test = new QPushButton("Send a Test", m_statusCard);
    m_test->setIcon(Symbols::icon("antenna.radiowaves", t.accent));
    m_testResult = new QLabel(m_statusCard);
    m_testResult->setObjectName("k2Muted");
    m_testResult->setWordWrap(true);
    tr->addWidget(m_test);
    tr->addWidget(m_testResult, 1);
    b->addLayout(tr);

    m_embedCard = cardWith(page, "Embed", lay, &b, "data-pubkey lets the widget verify every signature itself");
    m_viewUrl = new QLineEdit(m_embedCard);
    m_viewUrl->setPlaceholderText("https://status.example.com   (the relay's public web URL; the feed host is filled in, change it if the web side differs)");
    m_viewUrl->setFont(Viz::monoFont(12));
    b->addWidget(m_viewUrl);
    m_snippet = new QPlainTextEdit(m_embedCard);
    m_snippet->setReadOnly(true);
    m_snippet->setFont(Viz::monoFont(12));
    m_snippet->setFixedHeight(96);
    m_snippet->setLineWrapMode(QPlainTextEdit::NoWrap);
    b->addWidget(m_snippet);
    auto *cr = new QHBoxLayout;
    m_copy = new QPushButton("Copy Snippet", m_embedCard);
    m_copy->setIcon(Symbols::icon("doc.text", t.ink2));
    cr->addWidget(m_copy);
    cr->addStretch(1);
    b->addLayout(cr);
    lay->addStretch(1);

    m_poll.setInterval(5000);
    connect(&m_poll, &QTimer::timeout, this, &SharePage::fetch);
    connect(m_pair, &QPushButton::clicked, this, &SharePage::pair);
    connect(m_link, &QLineEdit::returnPressed, this, &SharePage::pair);
    connect(m_unpair, &QPushButton::clicked, this, &SharePage::unpair);
    connect(m_test, &QPushButton::clicked, this, &SharePage::sendTest);
    connect(m_copy, &QPushButton::clicked, this, [this] {
        QApplication::clipboard()->setText(m_snippet->toPlainText());
        Toast::show(this, "Embed snippet copied.", Toast::Success);
    });
    connect(m_viewUrl, &QLineEdit::textEdited, this, &SharePage::updateSnippet);
    auto onToggle = [this](const QString &key, QCheckBox *box) {
        QString what = key;
        what.replace('_', ' ');
        connect(box, &QCheckBox::toggled, this, [this, key, what](bool on) {
            if (!m_filling) post(QJsonObject{{key, on}}, what);
        });
    };
    onToggle("enabled", m_enabled);
    onToggle("include_camera", m_camera);
    onToggle("include_lapse", m_lapse);
    onToggle("include_model", m_model);
    connect(m_statusInt, &QSpinBox::editingFinished, this, [this] {
        if (!m_filling && m_statusInt->value() != m_s.value("status_interval_s").toInt()) post(QJsonObject{{"status_interval_s", m_statusInt->value()}}, "status interval");
    });
    connect(m_cameraInt, &QSpinBox::editingFinished, this, [this] {
        if (!m_filling && m_cameraInt->value() != m_s.value("camera_interval_s").toInt()) post(QJsonObject{{"camera_interval_s", m_cameraInt->value()}}, "camera interval");
    });
    apply({});
}

void SharePage::setActive(bool on) {
    Page::setActive(on);
    if (on) {
        m_poll.start();
        fetch();
    } else {
        m_poll.stop();
    }
}

void SharePage::refresh() { fetch(); }

void SharePage::fetch() {
    m_app->api()->get("/api/share", [this](const QJsonValue &v, const QString &err, int code) {
        if (!err.isEmpty()) {
            m_banner->setText(code == 404 ? "This k2ctl has no share endpoint yet (GET /api/share). Update the printer's k2ctl to pair it with a relay."
                                          : "Share settings: " + err);
            m_banner->show();
            for (QFrame *f : {m_pairCard, m_shareCard, m_statusCard, m_embedCard}) f->setEnabled(false);
            return;
        }
        m_banner->hide();
        for (QFrame *f : {m_pairCard, m_shareCard, m_statusCard, m_embedCard}) f->setEnabled(true);
        apply(v.toObject());
    }, this);
}

void SharePage::apply(const QJsonObject &s) {
    const Viz::Theme t = Viz::Theme::current();
    m_s = s;
    m_filling = true;
    const bool paired = !s.value("channel_id").toString().isEmpty() && s.value("has_key").toBool();
    if (paired)
        m_pairState->setText(QString::fromUtf8("<span style='color:%1'>●</span> Paired with <b>%2</b>, channel <code>%3</code>")
                                 .arg(t.ok.name(), s.value("relay_host").toString().toHtmlEscaped(), s.value("channel_id").toString().toHtmlEscaped()));
    else m_pairState->setText(QString::fromUtf8("<span style='color:%1'>●</span> Not paired. Paste the link from <code>k2share channel new</code> below.").arg(t.dim.name()));
    m_link->setVisible(!paired);
    m_pair->setVisible(!paired);
    m_unpair->setVisible(paired);
    m_enabled->setChecked(s.value("enabled").toBool());
    m_enabled->setEnabled(paired);
    m_camera->setChecked(s.value("include_camera").toBool());
    m_lapse->setChecked(s.value("include_lapse").toBool());
    m_model->setChecked(s.value("include_model").toBool());
    m_statusInt->setValue(qMax(1, s.value("status_interval_s").toInt(2)));
    m_cameraInt->setValue(qMax(5, s.value("camera_interval_s").toInt(15)));
    QStringList st;
    if (!paired) st << "no relay paired";
    else {
        st << (s.value("enabled").toBool() ? (s.value("running").toBool() ? "running" : "enabled, publisher not running") : "sharing is off");
        const QString tr = s.value("transport").toString();
        st << "transport " + (tr.isEmpty() ? QString("none yet") : tr.toUpper());
        const QDateTime lp = parseTime(s.value("last_publish")), la = parseTime(s.value("last_ack"));
        st << "last publish " + (lp.isValid() && lp.toSecsSinceEpoch() > 0 ? fmtAge(lp.toUTC()) : QString("never"));
        st << "last ack " + (la.isValid() && la.toSecsSinceEpoch() > 0 ? fmtAge(la.toUTC()) : QString("never"));
        st << QString("seq %1").arg(s.value("seq").toVariant().toLongLong()) << QString("lost %1").arg(s.value("lost").toInt()) << QString("job %1").arg(s.value("job").toVariant().toLongLong());
        const QJsonObject sent = s.value("sent").toObject();
        st << QString("sent: status %1, camera %2, lapse %3, path %4").arg(sent.value("status").toInt()).arg(sent.value("camera").toInt()).arg(sent.value("lapse").toInt()).arg(sent.value("path").toInt());
        if (!s.value("last_error").toString().isEmpty()) st << QString("<span style='color:%1'>last error: %2</span>").arg(t.fail.name(), s.value("last_error").toString().toHtmlEscaped());
    }
    m_status->setText(st.join("<br>"));
    m_test->setEnabled(paired);
    m_embedCard->setEnabled(paired);
    if (paired && m_viewUrl->text().isEmpty()) {
        const QString host = s.value("relay_host").toString().section(':', 0, 0);
        if (!host.isEmpty()) m_viewUrl->setText("https://" + host);
    }
    m_filling = false;
    updateSnippet();
}

void SharePage::updateSnippet() {
    const QString ch = m_s.value("channel_id").toString();
    QString base = m_viewUrl->text().trimmed();
    while (base.endsWith('/')) base.chop(1);
    if (ch.isEmpty()) {
        m_snippet->setPlainText("(pair with a relay first)");
        return;
    }
    const QString key = m_s.value("pubkey").toString();
    m_snippet->setPlainText(QString("<div data-k2share=\"%1/c/%2\"%3\n     style=\"width:100%;aspect-ratio:16/9\"></div>\n<script src=\"%1/widget.js\" defer></script>")
                                .arg(base, ch, key.isEmpty() ? QString() : QString(" data-pubkey=\"%1\"").arg(key)));
}

void SharePage::post(const QJsonObject &body, const QString &what) {
    m_app->api()->post("/api/share", body, [this, what](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty()) {
            Toast::show(this, QString("Could not change %1: %2").arg(what, err), Toast::Error);
            fetch();
            return;
        }
        apply(v.toObject());
        Toast::show(this, QString("Share: %1 saved.").arg(what), Toast::Success);
    }, this);
}

void SharePage::pair() {
    const QString link = m_link->text().trimmed();
    if (!link.startsWith("k2share")) {
        Toast::show(this, "That is not a k2share link (it starts with k2share2://).", Toast::Warning);
        return;
    }
    m_pair->setEnabled(false);
    m_app->api()->post("/api/share/link", QJsonObject{{"link", link}}, [this](const QJsonValue &v, const QString &err, int) {
        m_pair->setEnabled(true);
        if (!err.isEmpty()) {
            Toast::show(this, "Pairing failed: " + err, Toast::Error);
            return;
        }
        m_link->clear();
        apply(v.toObject());
        Toast::show(this, "Paired. Turn on \"Share my print status\" when you are ready.", Toast::Success);
        fetch();
    }, this);
}

void SharePage::unpair() {
    if (!Viz::confirmControl(this, "Unpair from the relay?", "k2ctl forgets the relay, the channel and its key, turns sharing off and clears the channel on the relay. "
                                                               "Pairing again needs a new link.", "Unpair", "Keep the pairing"))
        return;
    m_app->api()->del("/api/share/link", [this](const QJsonValue &v, const QString &err, int) {
        if (!err.isEmpty()) {
            Toast::show(this, "Unpair failed: " + err, Toast::Error);
            return;
        }
        apply(v.toObject());
        Toast::show(this, "Unpaired.", Toast::Success);
        fetch();
    }, this);
}

void SharePage::sendTest() {
    m_test->setEnabled(false);
    m_testResult->setText("Sending a status to the relay...");
    m_app->api()->post("/api/share/test", {}, [this](const QJsonValue &v, const QString &err, int code) {
        m_test->setEnabled(true);
        if (!err.isEmpty()) {
            m_testResult->setText(QString("<span style='color:%1'>Test failed%2: %3</span>").arg(Viz::Theme::current().fail.name(), code > 0 ? QString(" (HTTP %1)").arg(code) : QString(), err.toHtmlEscaped()));
            return;
        }
        const QJsonObject o = v.toObject();
        QStringList l;
        for (auto it = o.begin(); it != o.end(); ++it) l << it.key() + " " + (it.value().isString() ? it.value().toString() : it.value().toVariant().toString());
        m_testResult->setText(QString("<span style='color:%1'>Sent.</span> %2").arg(Viz::Theme::current().ok.name(), l.join(QString::fromUtf8("  ·  ")).toHtmlEscaped()));
        fetch();
    }, this, 30000);
}
