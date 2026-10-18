#include "cfspage.h"

#include <QColorDialog>
#include <QDialogButtonBox>
#include <QGridLayout>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QInputDialog>
#include <QJsonArray>
#include <QLabel>
#include <QLineEdit>
#include <QMouseEvent>
#include <QPushButton>
#include <QRegularExpression>
#include <QScrollArea>
#include <QStyle>
#include <QTreeWidget>
#include <QVBoxLayout>

#include "symbols.h"
#include "theme.h"
#include "tray.h"
#include "util.h"

// ---- BayTile -----------------------------------------------------------------------------------

BayTile::BayTile(QWidget *parent) : QFrame(parent) {
    setObjectName("k2Tile");
    setCursor(Qt::PointingHandCursor);
    setMinimumWidth(170);
    auto *l = new QVBoxLayout(this);
    l->setContentsMargins(14, 12, 14, 12);
    l->setSpacing(6);
    auto *top = new QHBoxLayout;
    top->setSpacing(10);
    m_swatch = new QLabel(this);
    m_swatch->setFixedSize(44, 44);
    top->addWidget(m_swatch);
    auto *col = new QVBoxLayout;
    col->setSpacing(2);
    m_label = new QLabel(this);
    m_label->setFont(Viz::monoFont(14, true));
    m_pill = new QLabel(this);
    auto *lr = new QHBoxLayout;
    lr->setSpacing(8);
    lr->addWidget(m_label);
    lr->addWidget(m_pill);
    lr->addStretch(1);
    col->addLayout(lr);
    m_name = new QLabel(this);
    QFont nf = m_name->font();
    nf.setWeight(QFont::DemiBold);
    m_name->setFont(nf);
    m_name->setWordWrap(true);
    col->addWidget(m_name);
    top->addLayout(col, 1);
    l->addLayout(top);
    m_sub = new QLabel(this);
    m_sub->setObjectName("k2Muted");
    m_sub->setFont(Viz::monoFont(11));
    m_sub->setWordWrap(true);
    l->addWidget(m_sub);
    m_note = new QLabel(this);
    m_note->setObjectName("k2Dim");
    m_note->setWordWrap(true);
    l->addWidget(m_note);
}

void BayTile::setSlot(const QJsonObject &box, const QJsonObject &slot, bool feeding, bool printing) {
    const Viz::Theme t = Viz::Theme::current();
    m_box = box.value("id").toInt();
    m_slot = slot.value("id").toInt();
    const QStringList cols = slotColors(slot);
    m_swatch->setPixmap(Viz::swatch(cols, 44, 44, devicePixelRatioF(), 10));
    m_label->setText(slot.value("label").toString());
    const bool empty = slot.value("name").toString().isEmpty();
    m_name->setText(empty ? QString("Empty") : (slot.value("vendor").toString() + " " + slot.value("name").toString()).simplified());
    QStringList sub;
    if (!empty) {
        if (!slot.value("type").toString().isEmpty()) sub << slot.value("type").toString();
        if (slot.value("max_temp").toDouble() > 0) sub << QString::fromUtf8("%1-%2°").arg(slot.value("min_temp").toDouble(), 0, 'f', 0).arg(slot.value("max_temp").toDouble(), 0, 'f', 0);
        if (slot.value("pressure").toDouble() > 0) sub << QString("PA %1").arg(slot.value("pressure").toDouble());
        if (slot.value("percent").toInt() > 0) sub << QString("%1% left").arg(slot.value("percent").toInt());
        if (cols.size() > 1) sub << QString("rainbow x%1").arg(cols.size());
    }
    m_sub->setText(sub.join(QString::fromUtf8("  ·  ")));
    if (feeding) {
        Viz::pill(m_pill, "Feeding", t.accent);
        m_pill->show();
    } else {
        m_pill->hide();
    }
    static const QRegularExpression flexRe("TPU|TPE|FLEX", QRegularExpression::CaseInsensitiveOption);
    QString note;
    if (box.value("type").toInt() == 0 && flexRe.match(slot.value("type").toString() + " " + slot.value("name").toString()).hasMatch())
        note = "Flexible filament in a CFS bay: the CFS cannot feed it. Use the external holder.";
    else if (printing && feeding) note = "Locked while it feeds the print.";
    m_note->setText(note);
    m_note->setVisible(!note.isEmpty());
    setAccessibleName(QString("%1, %2").arg(m_label->text(), m_name->text()));
}

void BayTile::mouseReleaseEvent(QMouseEvent *e) {
    if (e->button() == Qt::LeftButton) emit clicked(m_box, m_slot);
}
void BayTile::enterEvent(QEnterEvent *) {
    setProperty("hover", true);
    style()->unpolish(this);
    style()->polish(this);
}
void BayTile::leaveEvent(QEvent *) {
    setProperty("hover", false);
    style()->unpolish(this);
    style()->polish(this);
}

// ---- ProfilePicker -----------------------------------------------------------------------------

ProfilePicker::ProfilePicker(TrayApp *app, const QJsonObject &box, const QJsonObject &slot, QWidget *parent) : QDialog(parent), m_app(app), m_box(box), m_slot(slot) {
    setWindowTitle(QString("Bay %1").arg(slot.value("label").toString()));
    resize(640, 560);
    const Viz::Theme t = Viz::Theme::current();
    auto *lay = new QVBoxLayout(this);
    lay->setContentsMargins(20, 18, 20, 16);
    lay->setSpacing(10);
    auto *head = new QHBoxLayout;
    head->setSpacing(12);
    auto *sw = new QLabel(this);
    sw->setPixmap(Viz::swatch(slotColors(slot), 40, 40, devicePixelRatioF(), 10));
    head->addWidget(sw);
    auto *hc = new QVBoxLayout;
    hc->setSpacing(2);
    auto *title = new QLabel(QString("%1  in  %2").arg(slot.value("label").toString(), box.value("name").toString()), this);
    QFont tf = title->font();
    tf.setPixelSize(16);
    tf.setWeight(QFont::DemiBold);
    title->setFont(tf);
    hc->addWidget(title);
    const bool empty = slot.value("name").toString().isEmpty();
    hc->addWidget(Viz::mutedLabel(empty ? QString("Nothing recorded in this bay.") : QString("Now: %1 %2 (%3)").arg(slot.value("vendor").toString(), slot.value("name").toString(), slot.value("type").toString()), this));
    head->addLayout(hc, 1);
    lay->addLayout(head);
    const bool cfsBay = box.value("type").toInt() == 0;
    if (cfsBay)
        lay->addWidget(Viz::mutedLabel("A CFS bay refuses what the CFS cannot feed. Soft refusals (brittle, abrasive, oversize spools) can be loaded anyway after a warning; "
                                       "flexible filament (TPU, TPE) is a hard refusal with no override, because it binds in the hub: load it on the external holder instead.", this));
    m_search = new QLineEdit(this);
    m_search->setPlaceholderText("Search vendor, name or type");
    m_search->setClearButtonEnabled(true);
    lay->addWidget(m_search);
    m_tree = new QTreeWidget(this);
    m_tree->setHeaderLabels({"Profile", "Type", "Nozzle", "CFS"});
    m_tree->setRootIsDecorated(true);
    m_tree->setAlternatingRowColors(true);
    m_tree->header()->setSectionResizeMode(0, QHeaderView::Stretch);
    m_tree->header()->setStretchLastSection(false);
    lay->addWidget(m_tree, 1);
    m_why = new QLabel(this);
    m_why->setObjectName("k2Muted");
    m_why->setWordWrap(true);
    lay->addWidget(m_why);
    auto *bb = new QHBoxLayout;
    auto *color = new QPushButton("Change Color...", this);
    color->setIcon(Symbols::icon("paintpalette", t.ink2));
    auto *rainbow = new QPushButton("Rainbow Spool...", this);
    bb->addWidget(color);
    bb->addWidget(rainbow);
    bb->addStretch(1);
    auto *cancel = new QPushButton("Cancel", this);
    m_set = new QPushButton("Set Bay", this);
    m_set->setObjectName("k2Primary");
    m_set->setDefault(true);
    m_set->setEnabled(false);
    bb->addWidget(cancel);
    bb->addWidget(m_set);
    lay->addLayout(bb);

    const int boxId = box.value("id").toInt(), slotId = slot.value("id").toInt();
    const bool locked = m_app->state() == "printing" && (slot.value("selected").toBool() || m_app->status().value("cfs").toObject().value("active").toString() == slot.value("label").toString());
    if (locked) {
        m_why->setText("This bay feeds the running print: k2ctl refuses changes to it until the print is done or paused.");
        m_tree->setEnabled(false);
        color->setEnabled(false);
        rainbow->setEnabled(false);
    }
    connect(cancel, &QPushButton::clicked, this, &QDialog::reject);
    connect(m_search, &QLineEdit::textChanged, this, [this] { fill(); });
    connect(m_tree, &QTreeWidget::currentItemChanged, this, [this](QTreeWidgetItem *it) {
        const QString id = it ? it->data(0, Qt::UserRole).toString() : QString();
        m_set->setEnabled(!id.isEmpty());
        if (!it) return;
        const QJsonObject p = m_app->profile(id);
        QStringList why;
        if (!p.isEmpty()) {
            const QJsonObject rule = p.value("cfs").toObject();
            if (p.contains("cfs") && !rule.value("ok").toBool()) why << "Not CFS-compatible: " + rule.value("reason").toString();
            if (p.contains("dry")) why << QString::fromUtf8("Dry %1 °C for %2 h").arg(p.value("dry").toObject().value("temp_c").toInt()).arg(p.value("dry").toObject().value("hours").toInt());
            for (const QJsonValue &w : p.value("warnings").toArray()) why << w.toString();
            if (!p.value("notes").toString().isEmpty()) why << p.value("notes").toString();
        }
        m_why->setText(why.join("\n"));
    });
    auto setIt = [this, boxId, slotId] {
        QTreeWidgetItem *it = m_tree->currentItem();
        const QString id = it ? it->data(0, Qt::UserRole).toString() : QString();
        if (id.isEmpty()) return;
        m_app->setMaterial(boxId, slotId, id, QString(), {}, false, this);
        accept();
    };
    connect(m_set, &QPushButton::clicked, this, setIt);
    connect(m_tree, &QTreeWidget::itemActivated, this, [setIt](QTreeWidgetItem *it, int) {
        if (!it->data(0, Qt::UserRole).toString().isEmpty()) setIt();
    });
    const QStringList cur = slotColors(slot);
    connect(color, &QPushButton::clicked, this, [this, boxId, slotId, cur] {
        const QColor c = QColorDialog::getColor(QColor(cur.isEmpty() ? "#ffffff" : cur.first()), this, "Slot color");
        if (!c.isValid()) return;
        m_app->setMaterial(boxId, slotId, QString(), c.name(), {}, false, this);
        accept();
    });
    connect(rainbow, &QPushButton::clicked, this, [this, boxId, slotId, cur] {
        bool ok = false;
        const QString text = QInputDialog::getText(this, "Rainbow spool", "Colors along the spool, comma separated (2 to 8 hex values).\nThe printer is told the middle one; the list is kept by k2ctl.",
                                                   QLineEdit::Normal, cur.size() > 1 ? cur.join(", ") : "#ff4d6d, #ffb000, #3ddc84, #2b8cff, #b56cff", &ok);
        if (!ok) return;
        QStringList cs;
        for (QString c : text.split(',', Qt::SkipEmptyParts)) {
            c = c.trimmed();
            if (!c.startsWith('#')) c.prepend('#');
            if (QColor(c).isValid()) cs << c;
        }
        if (cs.size() < 2 || cs.size() > 8) {
            m_why->setText("A rainbow spool needs 2 to 8 valid #RRGGBB colors.");
            return;
        }
        m_app->setMaterial(boxId, slotId, QString(), QString(), cs, false, this);
        accept();
    });
    fill();
    m_search->setFocus();
}

void ProfilePicker::fill() {
    const Viz::Theme t = Viz::Theme::current();
    const QString q = m_search->text().trimmed();
    const bool cfsBay = m_box.value("type").toInt() == 0;
    m_tree->clear();
    QMap<QString, QTreeWidgetItem *> vendors;
    int shown = 0;
    for (const QJsonValue &pv : m_app->profiles()) {
        const QJsonObject p = pv.toObject();
        const QString hay = p.value("vendor").toString() + " " + p.value("name").toString() + " " + p.value("type").toString();
        if (!q.isEmpty() && !hay.contains(q, Qt::CaseInsensitive)) continue;
        const QString vendor = p.value("vendor").toString();
        QTreeWidgetItem *v = vendors.value(vendor);
        if (!v) {
            v = new QTreeWidgetItem(m_tree, {vendor});
            QFont f = v->font(0);
            f.setWeight(QFont::DemiBold);
            v->setFont(0, f);
            v->setFlags(Qt::ItemIsEnabled);
            vendors[vendor] = v;
        }
        const QJsonObject rule = p.value("cfs").toObject();
        const bool known = p.contains("cfs");
        const bool ok = !known || rule.value("ok").toBool();
        const QString cfsText = !known ? QString("?") : ok ? QString("ok") : (rule.value("reason").toString().contains("flex", Qt::CaseInsensitive) || p.value("type").toString().contains("TPU") ? "no (hard)" : "no");
        auto *it = new QTreeWidgetItem(v, {p.value("name").toString(), p.value("type").toString(), QString::fromUtf8("%1-%2°").arg(p.value("min_temp").toInt()).arg(p.value("max_temp").toInt()), cfsText});
        it->setData(0, Qt::UserRole, p.value("id").toString());
        if (QColor(p.value("color").toString()).isValid()) it->setIcon(0, QIcon(Viz::swatch({p.value("color").toString()}, 14, 14, devicePixelRatioF(), 3)));
        if (cfsBay && known && !ok) {
            it->setForeground(3, cfsText.contains("hard") ? t.fail : t.warn);
            it->setToolTip(3, rule.value("reason").toString());
        } else if (known && ok) {
            it->setForeground(3, t.ok);
        }
        ++shown;
    }
    m_tree->expandAll();
    if (!shown) {
        auto *none = new QTreeWidgetItem(m_tree, {m_app->profiles().isEmpty() ? QString("The catalog has not loaded yet") : QString("Nothing matches")});
        none->setFlags(Qt::NoItemFlags);
    }
    m_tree->resizeColumnToContents(1);
    m_tree->resizeColumnToContents(2);
    m_tree->resizeColumnToContents(3);
}

// ---- CfsPage -----------------------------------------------------------------------------------

CfsPage::CfsPage(TrayApp *app, QWidget *parent) : Page(app, parent) {
    setWindowTitle("CFS");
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
    m_summary = Viz::mutedLabel(QString(), page);
    lay->addWidget(m_summary);
    auto *boxes = new QWidget(page);
    m_boxes = new QVBoxLayout(boxes);
    m_boxes->setContentsMargins(0, 0, 0, 0);
    m_boxes->setSpacing(14);
    lay->addWidget(boxes);
    lay->addStretch(1);
    connect(app, &TrayApp::statusUpdated, this, &CfsPage::rebuild);
    connect(app, &TrayApp::connectionChanged, this, &CfsPage::rebuild);
    rebuild();
}

void CfsPage::refresh() {
    m_app->pollProfiles();
    rebuild();
}

void CfsPage::rebuild() {
    const QJsonObject st = m_app->status();
    const QJsonObject cfs = st.value("cfs").toObject();
    const QJsonArray boxes = cfs.value("boxes").toArray();
    const bool printing = m_app->state() == "printing";
    // the tiles are rebuilt in place when the shape is unchanged
    QString shape;
    for (const QJsonValue &bv : boxes) shape += QString::number(bv.toObject().value("id").toInt()) + ":" + QString::number(bv.toObject().value("slots").toArray().size()) + ";";
    if (property("k2Shape").toString() != shape) {
        setProperty("k2Shape", shape);
        for (QWidget *w : m_cards) w->deleteLater();
        m_cards.clear();
        for (const QJsonValue &bv : boxes) {
            const QJsonObject box = bv.toObject();
            QFrame *cardF = Viz::card(this);
            auto *cl = new QVBoxLayout(cardF);
            cl->setContentsMargins(16, 14, 16, 16);
            cl->setSpacing(10);
            auto *head = new Viz::MicroHeader(box.value("name").toString(), cardF);
            head->setObjectName("k2BoxHead");
            cl->addWidget(head);
            auto *grid = new QGridLayout;
            grid->setSpacing(10);
            const QJsonArray bays = box.value("slots").toArray();
            for (int i = 0; i < bays.size(); ++i) {
                auto *tile = new BayTile(cardF);
                tile->setProperty("k2Slot", i);
                connect(tile, &BayTile::clicked, this, &CfsPage::openPicker);
                grid->addWidget(tile, 0, i);
                grid->setColumnStretch(i, 1);
            }
            cl->addLayout(grid);
            m_boxes->addWidget(cardF);
            m_cards << cardF;
        }
    }
    int loaded = 0, total = 0;
    for (int b = 0; b < boxes.size() && b < m_cards.size(); ++b) {
        const QJsonObject box = boxes.at(b).toObject();
        QString head = box.value("name").toString();
        if (box.value("type").toInt() == 0) head += QString::fromUtf8("   %1 °C  ·  %2 % RH").arg(box.value("temp").toDouble(), 0, 'f', 0).arg(box.value("humidity").toDouble(), 0, 'f', 0);
        else head += "   external spool holder: takes anything";
        if (auto *mh = m_cards[b]->findChild<Viz::MicroHeader *>("k2BoxHead")) mh->setText(head);
        const QJsonArray bays = box.value("slots").toArray();
        for (BayTile *tile : m_cards[b]->findChildren<BayTile *>()) {
            const int i = tile->property("k2Slot").toInt();
            if (i >= bays.size()) continue;
            const QJsonObject slot = bays.at(i).toObject();
            const bool feeding = slot.value("selected").toBool() || (!cfs.value("active").toString().isEmpty() && cfs.value("active").toString() == slot.value("label").toString());
            tile->setSlot(box, slot, feeding, printing);
            ++total;
            if (!slot.value("name").toString().isEmpty()) ++loaded;
        }
    }
    if (!m_app->online()) m_summary->setText("Offline: " + m_app->lastError());
    else if (boxes.isEmpty()) m_summary->setText("The printer reports no filament boxes.");
    else {
        QString s = QString("%1 of %2 bays loaded").arg(loaded).arg(total);
        if (!cfs.value("active").toString().isEmpty()) s += QString::fromUtf8("  ·  feeding %1").arg(cfs.value("active").toString());
        const QJsonObject map = cfs.value("tool_map").toObject();
        QStringList remaps;
        for (auto it = map.begin(); it != map.end(); ++it)
            if (it.key() != it.value().toString()) remaps << it.key() + QString::fromUtf8(" → ") + it.value().toString();
        if (!remaps.isEmpty()) s += QString::fromUtf8("  ·  tool map %1").arg(remaps.join(", "));
        s += ". Click a bay to set what is in it.";
        m_summary->setText(s);
    }
}

void CfsPage::openPicker(int box, int slot) {
    for (const QJsonValue &bv : m_app->status().value("cfs").toObject().value("boxes").toArray()) {
        const QJsonObject b = bv.toObject();
        if (b.value("id").toInt() != box) continue;
        for (const QJsonValue &sv : b.value("slots").toArray()) {
            if (sv.toObject().value("id").toInt() != slot) continue;
            auto *d = new ProfilePicker(m_app, b, sv.toObject(), window());
            d->setAttribute(Qt::WA_DeleteOnClose);
            d->show();
            return;
        }
    }
}
