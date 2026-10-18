#include "appicon.h"

#include <QPainter>
#include <QPainterPath>

namespace AppIcon {

static void drawGlyph(QPainter &p, const QRectF &r, bool dim) {
    QPainterPath tile;
    const double rad = r.width() * 0.22;
    tile.addRoundedRect(r, rad, rad);
    QLinearGradient g(r.topLeft(), r.bottomRight());
    g.setColorAt(0, dim ? QColor("#1a2029") : QColor("#182132"));
    g.setColorAt(1, dim ? QColor("#0b0e13") : QColor("#05070d"));
    p.fillPath(tile, g);
    const double w = r.width();
    // a faint cyan bloom top left, like the dashboard's ground
    p.save();
    p.setClipPath(tile);
    QRadialGradient bloom(r.left() + w * 0.2, r.top() + w * 0.1, w * 0.8);
    bloom.setColorAt(0, QColor(34, 211, 238, dim ? 20 : 48));
    bloom.setColorAt(1, QColor(34, 211, 238, 0));
    p.fillRect(r, bloom);
    // the nozzle: hotend block over a tapered tip
    const QColor ink = dim ? QColor("#6b7583") : QColor("#22d3ee");
    const double cx = r.center().x(), top = r.top() + w * 0.2, s = w / 16.0;
    QPainterPath n;
    n.moveTo(cx - 3.6 * s, top);
    n.lineTo(cx + 3.6 * s, top);
    n.lineTo(cx + 3.6 * s, top + 3.9 * s);
    n.lineTo(cx + 2.3 * s, top + 5.3 * s);
    n.lineTo(cx + 1.0 * s, top + 8.4 * s);
    n.lineTo(cx - 1.0 * s, top + 8.4 * s);
    n.lineTo(cx - 2.3 * s, top + 5.3 * s);
    n.lineTo(cx - 3.6 * s, top + 3.9 * s);
    n.closeSubpath();
    p.setPen(Qt::NoPen);
    QColor glow = ink;
    glow.setAlpha(dim ? 0 : 70);
    p.setBrush(glow);
    p.setPen(QPen(glow, s * 1.6));
    p.drawPath(n);
    p.setPen(Qt::NoPen);
    p.setBrush(ink);
    p.drawPath(n);
    // the heater fins
    p.setBrush(dim ? QColor("#0b0e13") : QColor("#05070d"));
    for (int i = 0; i < 2; ++i) p.drawRect(QRectF(cx - 3.6 * s, top + (1.1 + i * 1.4) * s, 7.2 * s, 0.55 * s));
    // the filament bead
    p.setBrush(dim ? QColor("#6b7583") : QColor("#e6edf5"));
    p.drawEllipse(QPointF(cx, top + 9.9 * s), 1.0 * s, 1.0 * s);
    // the spectrum stripe along the bottom, k2ctl's own mark
    QLinearGradient spec(r.left() + w * 0.18, 0, r.right() - w * 0.18, 0);
    const char *cs[5] = {"#ff4d6d", "#ffb000", "#3ddc84", "#2b8cff", "#b56cff"};
    for (int i = 0; i < 5; ++i) {
        QColor c(cs[i]);
        if (dim) c = QColor::fromHsvF(c.hueF(), 0.15, 0.45);
        spec.setColorAt(i / 4.0, c);
    }
    p.setBrush(spec);
    p.drawRoundedRect(QRectF(r.left() + w * 0.18, r.bottom() - w * 0.19, w * 0.64, w * 0.06), w * 0.03, w * 0.03);
    p.restore();
    // a hairline on the tile
    p.setPen(QPen(QColor(255, 255, 255, dim ? 14 : 26), qMax(1.0, w * 0.008)));
    p.setBrush(Qt::NoBrush);
    p.drawPath(tile);
}

QPixmap pixmap(State st, double progress, int size, bool attention) {
    QPixmap px(size, size);
    px.fill(Qt::transparent);
    QPainter p(&px);
    p.setRenderHint(QPainter::Antialiasing);
    const double s = size;
    drawGlyph(p, QRectF(s * 0.02, s * 0.02, s * 0.96, s * 0.96), st == State::Offline);
    if (attention) {
        p.setPen(QPen(QColor("#05070d"), s * 0.03));
        p.setBrush(QColor("#f87171"));
        p.drawEllipse(QRectF(s * 0.0, s * 0.0, s * 0.3, s * 0.3));
    }
    QColor c;
    switch (st) {
    case State::Idle: return px;
    case State::Printing: c = QColor("#22d3ee"); break;
    case State::Paused: c = QColor("#fbbf24"); break;
    case State::Error: c = QColor("#f87171"); break;
    case State::Complete: c = QColor("#34d399"); break;
    case State::Offline: c = QColor("#f87171"); break;
    case State::Heating: c = QColor("#fb923c"); break;
    case State::Setup: c = QColor("#22d3ee"); break;
    case State::Busy: c = QColor("#b56cff"); break;
    }
    const QRectF badge(s * 0.6, s * 0.6, s * 0.38, s * 0.38);
    p.setPen(QPen(QColor("#05070d"), s * 0.035));
    if ((st == State::Printing || st == State::Heating || st == State::Setup || st == State::Busy) && progress >= 0) {
        p.setBrush(QColor(c.red(), c.green(), c.blue(), 80));
        p.drawEllipse(badge);
        p.setPen(Qt::NoPen);
        p.setBrush(c);
        p.drawPie(badge.adjusted(s * 0.02, s * 0.02, -s * 0.02, -s * 0.02), 90 * 16, int(-360 * 16 * qBound(0.0, progress, 1.0)));
    } else {
        p.setBrush(c);
        p.drawEllipse(badge);
        if (st == State::Paused) {
            p.setPen(Qt::NoPen);
            p.setBrush(QColor("#05070d"));
            const double bw = s * 0.06, bh = s * 0.17, cx = badge.center().x(), cy = badge.center().y();
            p.drawRect(QRectF(cx - bw * 1.5, cy - bh / 2, bw, bh));
            p.drawRect(QRectF(cx + bw * 0.5, cy - bh / 2, bw, bh));
        }
    }
    return px;
}

QIcon icon(State st, double progress, bool attention) {
    QIcon i;
    for (int sz : {16, 22, 32, 44, 64, 128}) i.addPixmap(pixmap(st, progress, sz, attention));
    return i;
}

// The artwork, read from the resource once. A missing resource (a build without it) falls back
// to the drawn glyph so the app still has an icon.
static const QPixmap &artwork() {
    static const QPixmap px(":/k2ctl-icon-1024.png");
    return px;
}

QPixmap appPixmap(int size) {
    const QPixmap &art = artwork();
    if (art.isNull()) return pixmap(State::Idle, -1, size);
    if (art.width() == size) return art;
    return art.scaled(size, size, Qt::KeepAspectRatio, Qt::SmoothTransformation);
}

QIcon appIcon() {
    QIcon i;
    for (int sz : {16, 32, 64, 128, 256, 512, 1024}) i.addPixmap(appPixmap(sz));
    return i;
}

bool writePng(const QString &path, int size) { return appPixmap(size).save(path, "PNG"); }

} // namespace AppIcon
