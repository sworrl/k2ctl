#include "symbols.h"

#include <QApplication>
#include <QPainter>
#include <QPainterPath>
#include <QPalette>
#include <QStringList>
#include <QtMath>

namespace Symbols {

// The nozzle: a hotend block over a tapered tip, the mark every page of K2ctl shares.
static QPainterPath nozzlePath(double cx, double top, double s) {
    QPainterPath n;
    n.moveTo(cx - 3.6 * s, top);
    n.lineTo(cx + 3.6 * s, top);
    n.lineTo(cx + 3.6 * s, top + 4.0 * s);
    n.lineTo(cx + 2.4 * s, top + 5.4 * s);
    n.lineTo(cx + 1.0 * s, top + 8.6 * s);
    n.lineTo(cx - 1.0 * s, top + 8.6 * s);
    n.lineTo(cx - 2.4 * s, top + 5.4 * s);
    n.lineTo(cx - 3.6 * s, top + 4.0 * s);
    n.closeSubpath();
    return n;
}

// Every symbol is drawn on a 16 x 16 grid; the painter is scaled to the target rect.
void draw(QPainter &p, const QString &n, const QRectF &r, const QColor &c) {
    p.save();
    p.setRenderHint(QPainter::Antialiasing);
    p.translate(r.topLeft());
    p.scale(r.width() / 16.0, r.height() / 16.0);
    QPen pen(c, 1.5, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin);
    p.setPen(pen);
    p.setBrush(Qt::NoBrush);
    auto fill = [&](const QPainterPath &path) {
        p.setPen(Qt::NoPen);
        p.setBrush(c);
        p.drawPath(path);
        p.setPen(pen);
        p.setBrush(Qt::NoBrush);
    };

    if (n == "square.grid.2x2") {
        for (double x : {1.75, 9.25})
            for (double y : {1.75, 9.25}) p.drawRoundedRect(QRectF(x, y, 5, 5), 1.4, 1.4);
    } else if (n == "cube") {
        QPainterPath cu;
        cu.moveTo(8, 1.75);
        cu.lineTo(14, 4.9);
        cu.lineTo(14, 11.1);
        cu.lineTo(8, 14.25);
        cu.lineTo(2, 11.1);
        cu.lineTo(2, 4.9);
        cu.closeSubpath();
        p.drawPath(cu);
        p.drawLine(QPointF(2, 4.9), QPointF(8, 8));
        p.drawLine(QPointF(14, 4.9), QPointF(8, 8));
        p.drawLine(QPointF(8, 8), QPointF(8, 14.25));
    } else if (n == "film") {
        p.drawRoundedRect(QRectF(1.75, 2.75, 12.5, 10.5), 1.6, 1.6);
        p.drawLine(QPointF(4.75, 2.75), QPointF(4.75, 13.25));
        p.drawLine(QPointF(11.25, 2.75), QPointF(11.25, 13.25));
        for (double y : {5.0, 8.0, 11.0}) {
            p.drawLine(QPointF(1.75, y), QPointF(4.75, y));
            p.drawLine(QPointF(11.25, y), QPointF(14.25, y));
        }
    } else if (n == "camera") {
        QPainterPath cam;
        cam.moveTo(1.75, 5.5);
        cam.quadTo(1.75, 4.25, 3.0, 4.25);
        cam.lineTo(5.0, 4.25);
        cam.lineTo(6.2, 2.5);
        cam.lineTo(9.8, 2.5);
        cam.lineTo(11.0, 4.25);
        cam.lineTo(13.0, 4.25);
        cam.quadTo(14.25, 4.25, 14.25, 5.5);
        cam.lineTo(14.25, 12.0);
        cam.quadTo(14.25, 13.25, 13.0, 13.25);
        cam.lineTo(3.0, 13.25);
        cam.quadTo(1.75, 13.25, 1.75, 12.0);
        cam.closeSubpath();
        p.drawPath(cam);
        p.drawEllipse(QPointF(8, 8.5), 2.75, 2.75);
    } else if (n == "square.stack.3d" || n == "cfs") {
        // four bays in a box
        p.drawRoundedRect(QRectF(1.75, 3.25, 12.5, 10), 1.8, 1.8);
        for (double x : {4.3, 6.75, 9.25, 11.7}) {
            QPainterPath d;
            d.addEllipse(QPointF(x, 8.25), 1.0, 1.0);
            fill(d);
        }
        p.drawLine(QPointF(5.0, 3.25), QPointF(5.0, 1.5));
        p.drawLine(QPointF(11.0, 3.25), QPointF(11.0, 1.5));
    } else if (n == "dollarsign.circle") {
        p.drawEllipse(QPointF(8, 8), 6.5, 6.5);
        QPainterPath s;
        s.moveTo(10.0, 5.9);
        s.quadTo(9.6, 4.9, 8.0, 4.9);
        s.quadTo(6.0, 4.9, 6.0, 6.5);
        s.quadTo(6.0, 7.8, 8.0, 8.0);
        s.quadTo(10.0, 8.2, 10.0, 9.5);
        s.quadTo(10.0, 11.1, 8.0, 11.1);
        s.quadTo(6.4, 11.1, 6.0, 10.1);
        p.drawPath(s);
        p.drawLine(QPointF(8, 3.9), QPointF(8, 12.1));
    } else if (n == "waveform") {
        QPainterPath w;
        w.moveTo(1.5, 8.5);
        w.lineTo(4.0, 8.5);
        w.lineTo(5.5, 4.0);
        w.lineTo(7.5, 12.5);
        w.lineTo(9.5, 6.0);
        w.lineTo(10.8, 8.5);
        w.lineTo(14.5, 8.5);
        p.drawPath(w);
    } else if (n == "antenna.radiowaves") {
        p.drawLine(QPointF(8, 7.5), QPointF(8, 14.5));
        QPainterPath d;
        d.addEllipse(QPointF(8, 6.0), 1.4, 1.4);
        fill(d);
        for (double rr : {4.0, 6.5}) {
            p.drawArc(QRectF(8 - rr, 6 - rr, 2 * rr, 2 * rr), 150 * 16, 60 * 16);
            p.drawArc(QRectF(8 - rr, 6 - rr, 2 * rr, 2 * rr), -30 * 16, 60 * 16);
        }
    } else if (n == "gearshape") {
        QPainterPath g;
        const int teeth = 8;
        for (int i = 0; i < teeth * 4; ++i) {
            const double a = 2 * M_PI * i / (teeth * 4);
            const double rr = (i % 4 == 0 || i % 4 == 1) ? 6.7 : 5.3;
            const QPointF q(8 + rr * std::cos(a), 8 + rr * std::sin(a));
            if (i == 0) g.moveTo(q);
            else g.lineTo(q);
        }
        g.closeSubpath();
        p.drawPath(g);
        p.drawEllipse(QPointF(8, 8), 2.2, 2.2);
    } else if (n == "info.circle") {
        p.drawEllipse(QPointF(8, 8), 6.5, 6.5);
        p.drawLine(QPointF(8, 7.25), QPointF(8, 11.25));
        QPainterPath dot;
        dot.addEllipse(QPointF(8, 4.9), 0.85, 0.85);
        fill(dot);
    } else if (n == "arrow.clockwise") {
        QPainterPath a;
        a.arcMoveTo(QRectF(2.25, 2.25, 11.5, 11.5), 80);
        a.arcTo(QRectF(2.25, 2.25, 11.5, 11.5), 80, 300);
        p.drawPath(a);
        QPainterPath head;
        head.moveTo(9.2, 0.8);
        head.lineTo(12.4, 3.0);
        head.lineTo(9.0, 5.0);
        p.drawPath(head);
    } else if (n == "globe") {
        p.drawEllipse(QPointF(8, 8), 6.5, 6.5);
        p.drawEllipse(QRectF(5.0, 1.5, 6.0, 13.0));
        p.drawLine(QPointF(1.5, 8), QPointF(14.5, 8));
        p.drawLine(QPointF(2.5, 5.0), QPointF(13.5, 5.0));
        p.drawLine(QPointF(2.5, 11.0), QPointF(13.5, 11.0));
    } else if (n == "pause") {
        QPainterPath b;
        b.addRoundedRect(QRectF(4.0, 3.0, 2.75, 10.0), 0.9, 0.9);
        b.addRoundedRect(QRectF(9.25, 3.0, 2.75, 10.0), 0.9, 0.9);
        fill(b);
    } else if (n == "play") {
        QPainterPath t;
        t.moveTo(5.0, 2.75);
        t.lineTo(13.0, 8.0);
        t.lineTo(5.0, 13.25);
        t.closeSubpath();
        fill(t);
    } else if (n == "stop") {
        QPainterPath b;
        b.addRoundedRect(QRectF(3.5, 3.5, 9.0, 9.0), 1.6, 1.6);
        fill(b);
    } else if (n == "lightbulb") {
        QPainterPath b;
        b.moveTo(5.5, 10.5);
        b.quadTo(2.5, 8.5, 2.75, 6.0);
        b.quadTo(3.2, 1.75, 8.0, 1.75);
        b.quadTo(12.8, 1.75, 13.25, 6.0);
        b.quadTo(13.5, 8.5, 10.5, 10.5);
        p.drawPath(b);
        p.drawLine(QPointF(5.5, 10.5), QPointF(10.5, 10.5));
        p.drawLine(QPointF(6.0, 12.5), QPointF(10.0, 12.5));
        p.drawLine(QPointF(6.75, 14.25), QPointF(9.25, 14.25));
    } else if (n == "fan") {
        for (int i = 0; i < 3; ++i) {
            p.save();
            p.translate(8, 8);
            p.rotate(i * 120.0);
            QPainterPath b;
            b.moveTo(0, -1.6);
            b.cubicTo(5.0, -3.0, 6.2, -7.0, 1.4, -6.6);
            b.cubicTo(-0.6, -6.4, -1.4, -4.0, 0, -1.6);
            p.drawPath(b);
            p.restore();
        }
        QPainterPath hub;
        hub.addEllipse(QPointF(8, 8), 1.4, 1.4);
        fill(hub);
    } else if (n == "checkmark.circle") {
        p.drawEllipse(QPointF(8, 8), 6.5, 6.5);
        QPainterPath ck;
        ck.moveTo(5.0, 8.2);
        ck.lineTo(7.1, 10.3);
        ck.lineTo(11.0, 5.8);
        p.drawPath(ck);
    } else if (n == "xmark.circle") {
        p.drawEllipse(QPointF(8, 8), 6.5, 6.5);
        p.drawLine(QPointF(5.6, 5.6), QPointF(10.4, 10.4));
        p.drawLine(QPointF(10.4, 5.6), QPointF(5.6, 10.4));
    } else if (n == "exclamationmark.triangle") {
        QPainterPath t;
        t.moveTo(8.0, 1.75);
        t.lineTo(14.75, 13.75);
        t.lineTo(1.25, 13.75);
        t.closeSubpath();
        p.drawPath(t);
        p.drawLine(QPointF(8, 6.0), QPointF(8, 9.25));
        QPainterPath dot;
        dot.addEllipse(QPointF(8, 11.6), 0.85, 0.85);
        fill(dot);
    } else if (n == "chevron.left") {
        QPainterPath ch;
        ch.moveTo(10.0, 2.75);
        ch.lineTo(4.75, 8.0);
        ch.lineTo(10.0, 13.25);
        p.drawPath(ch);
    } else if (n == "chevron.right") {
        QPainterPath ch;
        ch.moveTo(6.0, 2.75);
        ch.lineTo(11.25, 8.0);
        ch.lineTo(6.0, 13.25);
        p.drawPath(ch);
    } else if (n == "printer") {
        p.drawRoundedRect(QRectF(1.75, 6.0, 12.5, 6.0), 1.4, 1.4);
        p.drawRect(QRectF(4.5, 2.0, 7.0, 4.0));
        p.drawRect(QRectF(4.5, 10.0, 7.0, 4.25));
        QPainterPath dot;
        dot.addEllipse(QPointF(12.0, 8.5), 0.8, 0.8);
        fill(dot);
    } else if (n == "nozzle") {
        p.drawPath(nozzlePath(8, 2.0, 1.0));
        QPainterPath d;
        d.addEllipse(QPointF(8, 13.2), 1.1, 1.1);
        fill(d);
    } else if (n == "thermometer") {
        p.drawRoundedRect(QRectF(6.25, 1.75, 3.5, 8.5), 1.75, 1.75);
        p.drawEllipse(QPointF(8, 12.0), 2.6, 2.6);
        QPainterPath d;
        d.addEllipse(QPointF(8, 12.0), 1.2, 1.2);
        fill(d);
        p.drawLine(QPointF(8, 10.5), QPointF(8, 6.0));
    } else if (n == "drop") {
        QPainterPath d;
        d.moveTo(8, 1.75);
        d.cubicTo(4.5, 6.5, 3.0, 8.5, 3.0, 10.25);
        d.cubicTo(3.0, 13.0, 5.2, 14.5, 8, 14.5);
        d.cubicTo(10.8, 14.5, 13.0, 13.0, 13.0, 10.25);
        d.cubicTo(13.0, 8.5, 11.5, 6.5, 8, 1.75);
        p.drawPath(d);
    } else if (n == "square.and.arrow.down") {
        p.drawLine(QPointF(8, 1.75), QPointF(8, 9.5));
        QPainterPath a;
        a.moveTo(5.0, 6.75);
        a.lineTo(8, 9.75);
        a.lineTo(11.0, 6.75);
        p.drawPath(a);
        QPainterPath box;
        box.moveTo(4.5, 7.5);
        box.lineTo(3.0, 7.5);
        box.lineTo(3.0, 13.75);
        box.lineTo(13.0, 13.75);
        box.lineTo(13.0, 7.5);
        box.lineTo(11.5, 7.5);
        p.drawPath(box);
    } else if (n == "link") {
        QPainterPath a;
        a.addRoundedRect(QRectF(1.75, 5.75, 7.0, 4.5), 2.25, 2.25);
        QPainterPath b;
        b.addRoundedRect(QRectF(7.25, 5.75, 7.0, 4.5), 2.25, 2.25);
        p.save();
        p.setClipRect(QRectF(0, 0, 6.0, 16));
        p.drawPath(a);
        p.restore();
        p.save();
        p.setClipRect(QRectF(10.0, 0, 6.0, 16));
        p.drawPath(b);
        p.restore();
        p.drawLine(QPointF(5.5, 8.0), QPointF(10.5, 8.0));
    } else if (n == "doc.text") {
        QPainterPath d;
        d.moveTo(3.5, 2.75);
        d.quadTo(3.5, 1.75, 4.5, 1.75);
        d.lineTo(9.5, 1.75);
        d.lineTo(12.5, 4.75);
        d.lineTo(12.5, 13.25);
        d.quadTo(12.5, 14.25, 11.5, 14.25);
        d.lineTo(4.5, 14.25);
        d.quadTo(3.5, 14.25, 3.5, 13.25);
        d.closeSubpath();
        p.drawPath(d);
        for (double y : {7.0, 9.5, 12.0}) p.drawLine(QPointF(5.75, y), QPointF(10.25, y));
    } else if (n == "plus") {
        p.drawLine(QPointF(8, 2.5), QPointF(8, 13.5));
        p.drawLine(QPointF(2.5, 8), QPointF(13.5, 8));
    } else if (n == "magnifyingglass") {
        p.drawEllipse(QPointF(6.75, 6.75), 4.75, 4.75);
        p.drawLine(QPointF(10.25, 10.25), QPointF(14.25, 14.25));
    } else if (n == "macwindow") {
        p.drawRoundedRect(QRectF(1.75, 2.75, 12.5, 10.5), 2.0, 2.0);
        p.drawLine(QPointF(1.75, 5.75), QPointF(14.25, 5.75));
    } else if (n == "bolt") {
        QPainterPath b;
        b.moveTo(9.5, 1.25);
        b.lineTo(3.5, 9.0);
        b.lineTo(7.5, 9.0);
        b.lineTo(6.5, 14.75);
        b.lineTo(12.5, 7.0);
        b.lineTo(8.5, 7.0);
        b.closeSubpath();
        p.drawPath(b);
    } else if (n == "clock") {
        p.drawEllipse(QPointF(8, 8), 6.5, 6.5);
        p.drawLine(QPointF(8, 8), QPointF(8, 4.25));
        p.drawLine(QPointF(8, 8), QPointF(10.75, 9.75));
    } else if (n == "paintpalette") {
        QPainterPath pal;
        pal.addEllipse(QPointF(8, 8), 6.5, 6.5);
        p.drawPath(pal);
        for (const QPointF &q : {QPointF(5.0, 6.0), QPointF(8.0, 4.5), QPointF(11.0, 6.0), QPointF(4.8, 9.5)}) {
            QPainterPath d;
            d.addEllipse(q, 1.1, 1.1);
            fill(d);
        }
        QPainterPath thumb;
        thumb.addEllipse(QPointF(10.5, 10.5), 2.0, 2.0);
        p.drawPath(thumb);
    } else if (n == "photo") {
        p.drawRoundedRect(QRectF(1.75, 2.75, 12.5, 10.5), 1.6, 1.6);
        QPainterPath m;
        m.moveTo(2.5, 12.0);
        m.lineTo(6.0, 7.5);
        m.lineTo(8.5, 10.5);
        m.lineTo(10.5, 8.5);
        m.lineTo(13.5, 12.0);
        p.drawPath(m);
        QPainterPath sun;
        sun.addEllipse(QPointF(10.5, 5.75), 1.1, 1.1);
        fill(sun);
    } else {
        p.drawEllipse(QPointF(8, 8), 6, 6);
    }
    p.restore();
}

QPixmap pixmap(const QString &name, const QColor &color, int size, qreal dpr) {
    QPixmap pm(QSize(size, size) * dpr);
    pm.setDevicePixelRatio(dpr);
    pm.fill(Qt::transparent);
    QPainter p(&pm);
    draw(p, name, QRectF(0, 0, size, size), color);
    return pm;
}

QIcon icon(const QString &name, const QColor &color, int size) {
    const QColor c = color.isValid() ? color : qApp->palette().color(QPalette::WindowText);
    QColor disabled = c;
    disabled.setAlphaF(0.35);
    QIcon i;
    for (qreal dpr : {1.0, 2.0}) {
        i.addPixmap(pixmap(name, c, size, dpr), QIcon::Normal);
        i.addPixmap(pixmap(name, c, size, dpr), QIcon::Active);
        i.addPixmap(pixmap(name, Qt::white, size, dpr), QIcon::Selected);
        i.addPixmap(pixmap(name, disabled, size, dpr), QIcon::Disabled);
    }
    return i;
}

// ---- the menu bar item ------------------------------------------------------------------------

bool barAnimates(const Bar &b) {
    static const QStringList moving{"printing", "setup", "heating", "busy", "pausing", "resuming", "cancelling", "cooling"};
    return moving.contains(b.look) || (b.look == "klipper" && b.glyph == "dots");
}

// The badge for a look: the glyph the stage asks for, else the look's own.
static QString badgeFor(const Bar &b) {
    if (!b.glyph.isEmpty()) return b.glyph;
    if (b.look == "paused" || b.look == "pausing") return "pause";
    if (b.look == "resuming") return "play";
    if (b.look == "cancelling" || b.look == "cancelled") return "stop";
    if (b.look == "error" || b.look == "fault") return "bang";
    if (b.look == "complete") return "check";
    if (b.look == "heating") return "flame";
    if (b.look == "cooling") return "snow";
    if (b.look == "klipper") return "bolt";
    if (b.look == "setup" || b.look == "busy") return "dots";
    return QString();
}

// One badge glyph, centred in the badge disc b, in ink. Drawn on an 8-unit grid so it scales.
static void badgeGlyph(QPainter &p, const QString &g, const QRectF &b, const QColor &ink, double phase) {
    const QPointF c = b.center();
    const double u = b.width() / 8.0;
    auto P = [&](double x, double y) { return QPointF(c.x() + x * u, c.y() + y * u); };
    QPen pen(ink, 0.95 * u, Qt::SolidLine, Qt::RoundCap, Qt::RoundJoin);
    p.save();
    p.setPen(pen);
    p.setBrush(Qt::NoBrush);
    auto fillPath = [&](const QPainterPath &path) {
        p.setPen(Qt::NoPen);
        p.setBrush(ink);
        p.drawPath(path);
        p.setPen(pen);
        p.setBrush(Qt::NoBrush);
    };
    if (g == "pause") {
        QPainterPath bars;
        bars.addRoundedRect(QRectF(P(-1.9, -2.1), P(-0.6, 2.1)), 0.35 * u, 0.35 * u);
        bars.addRoundedRect(QRectF(P(0.6, -2.1), P(1.9, 2.1)), 0.35 * u, 0.35 * u);
        fillPath(bars);
    } else if (g == "play") {
        QPainterPath t;
        t.moveTo(P(-1.4, -2.3));
        t.lineTo(P(2.2, 0));
        t.lineTo(P(-1.4, 2.3));
        t.closeSubpath();
        fillPath(t);
    } else if (g == "stop") {
        QPainterPath sq;
        sq.addRoundedRect(QRectF(P(-1.8, -1.8), P(1.8, 1.8)), 0.4 * u, 0.4 * u);
        fillPath(sq);
    } else if (g == "check") {
        QPainterPath ck;
        ck.moveTo(P(-2.0, 0.1));
        ck.lineTo(P(-0.6, 1.5));
        ck.lineTo(P(2.0, -1.4));
        p.drawPath(ck);
    } else if (g == "bang") {
        QPainterPath bang;
        bang.addRoundedRect(QRectF(P(-0.6, -2.7), P(0.6, 0.9)), 0.5 * u, 0.5 * u);
        bang.addEllipse(P(0, 2.2), 0.7 * u, 0.7 * u);
        fillPath(bang);
    } else if (g == "flame") {
        QPainterPath f;
        f.moveTo(P(0.2, -3.0));
        f.cubicTo(P(2.9, -0.4), P(2.4, 2.9), P(0, 2.9));
        f.cubicTo(P(-2.4, 2.9), P(-2.6, 0.3), P(-1.0, -0.9));
        f.cubicTo(P(-0.9, 0.2), P(-0.3, 0.6), P(0.2, -3.0));
        fillPath(f);
    } else if (g == "home") {
        QPainterPath roof;
        roof.moveTo(P(-2.6, 0.2));
        roof.lineTo(P(0, -2.4));
        roof.lineTo(P(2.6, 0.2));
        p.drawPath(roof);
        p.drawRect(QRectF(P(-1.6, -0.3), P(1.6, 2.4)));
    } else if (g == "zcal") {
        p.drawLine(P(0, -2.7), P(0, 0.9));
        QPainterPath head;
        head.moveTo(P(-1.4, -0.4));
        head.lineTo(P(0, 1.0));
        head.lineTo(P(1.4, -0.4));
        p.drawPath(head);
        p.drawLine(P(-2.5, 2.4), P(2.5, 2.4));
    } else if (g == "grid") {
        QPainterPath d;
        for (double x : {-1.8, 0.0, 1.8})
            for (double y : {-1.8, 0.0, 1.8}) d.addEllipse(P(x, y), 0.62 * u, 0.62 * u);
        fillPath(d);
    } else if (g == "wipe") {
        for (double y : {-1.0, 1.2}) {
            QPainterPath w;
            w.moveTo(P(-2.6, y));
            w.quadTo(P(-1.3, y - 1.3), P(0, y));
            w.quadTo(P(1.3, y + 1.3), P(2.6, y));
            p.drawPath(w);
        }
    } else if (g == "drop") {
        QPainterPath d;
        d.moveTo(P(0, -3.0));
        d.cubicTo(P(2.7, 0.2), P(2.1, 2.9), P(0, 2.9));
        d.cubicTo(P(-2.1, 2.9), P(-2.7, 0.2), P(0, -3.0));
        fillPath(d);
    } else if (g == "list") {
        for (double y : {-1.7, 0.0, 1.7}) p.drawLine(P(-2.2, y), P(2.2, y));
    } else if (g == "load" || g == "unload") {
        const double s = g == "load" ? 1 : -1;
        p.drawLine(P(0, -2.6 * s), P(0, 2.2 * s));
        QPainterPath head;
        head.moveTo(P(-1.6, 0.7 * s));
        head.lineTo(P(0, 2.3 * s));
        head.lineTo(P(1.6, 0.7 * s));
        p.drawPath(head);
    } else if (g == "jog") {
        p.drawLine(P(0, -2.4), P(0, 2.4));
        for (double s : {1.0, -1.0}) {
            QPainterPath head;
            head.moveTo(P(-1.4, 1.1 * s));
            head.lineTo(P(0, 2.5 * s));
            head.lineTo(P(1.4, 1.1 * s));
            p.drawPath(head);
        }
    } else if (g == "snow") {
        for (int i = 0; i < 3; ++i) {
            const double a = i * M_PI / 3;
            p.drawLine(P(-2.6 * std::cos(a), -2.6 * std::sin(a)), P(2.6 * std::cos(a), 2.6 * std::sin(a)));
        }
    } else if (g == "bolt") {
        QPainterPath bo;
        bo.moveTo(P(0.7, -3.0));
        bo.lineTo(P(-1.8, 0.5));
        bo.lineTo(P(-0.1, 0.5));
        bo.lineTo(P(-0.7, 3.0));
        bo.lineTo(P(1.8, -0.6));
        bo.lineTo(P(0.1, -0.6));
        bo.closeSubpath();
        fillPath(bo);
    } else if (g == "ask") {
        QFont f = p.font();
        f.setBold(true);
        f.setPixelSize(qMax(1, int(std::lround(6.4 * u))));
        p.setFont(f);
        p.drawText(b, Qt::AlignCenter, "?");
    } else if (g == "dots") {
        // three dots, the lit one walking left to right
        const int lit = int(phase * 6) % 3;
        for (int i = 0; i < 3; ++i) {
            QColor c = ink;
            if (i != lit) c.setAlphaF(ink.alphaF() * 0.45);
            p.setPen(Qt::NoPen);
            p.setBrush(c);
            p.drawEllipse(P(-2.0 + 2.0 * i, 0), 0.8 * u, 0.8 * u);
        }
    }
    p.restore();
}

// The menu bar glyph as a template image: the nozzle, with the state drawn in the same single
// ink so the system can tint it: a ring while printing or heating, an open arc while setting up
// or busy, a badge cut out of the glyph, everything faint and struck through when offline.
static QPixmap menuBarPixmap(const Bar &bar, int size, qreal dpr) {
    QPixmap pm(QSize(size, size) * dpr);
    pm.setDevicePixelRatio(dpr);
    pm.fill(Qt::transparent);
    QPainter p(&pm);
    p.setRenderHint(QPainter::Antialiasing);
    p.scale(size / 18.0, size / 18.0);
    const QString &st = bar.look;
    const QColor ink(0, 0, 0, st == "offline" ? 110 : 255);
    const bool ring = st == "printing" || st == "heating" || st == "setup" || st == "busy" || st == "resuming" || st == "pausing" || st == "cancelling" || st == "cooling";
    const double k = ring ? 0.70 : 1.0;
    // the nozzle, filled, with the filament dot under it
    QPainterPath noz = nozzlePath(9, ring ? 4.4 : 2.6, k * 1.05);
    p.setPen(Qt::NoPen);
    p.setBrush(ink);
    p.drawPath(noz);
    p.drawEllipse(QPointF(9, ring ? 13.6 : 14.4), 1.15 * k, 1.15 * k);
    if (ring) {
        QColor faint = ink;
        faint.setAlpha(70);
        p.setPen(QPen(faint, 1.5));
        p.setBrush(Qt::NoBrush);
        const QRectF rr(1.0, 1.0, 16.0, 16.0);
        p.drawEllipse(rr);
        p.setPen(QPen(ink, 1.9, Qt::SolidLine, Qt::RoundCap));
        if (bar.progress >= 0) p.drawArc(rr, 90 * 16, -int(qBound(0.03, bar.progress, 1.0) * 360 * 16));
        else p.drawArc(rr, 90 * 16, -100 * 16);
    }
    // badges cut a hole first so they stay legible over the glyph
    auto hole = [&](const QRectF &r) {
        p.setCompositionMode(QPainter::CompositionMode_Clear);
        p.setPen(Qt::NoPen);
        p.setBrush(Qt::black);
        p.drawEllipse(r.adjusted(-1.3, -1.3, 1.3, 1.3));
        p.setCompositionMode(QPainter::CompositionMode_SourceOver);
    };
    const QString g = badgeFor(bar);
    const QRectF b(10.0, 10.0, 8.0, 8.0);
    if (st == "offline") {
        p.setCompositionMode(QPainter::CompositionMode_Clear);
        p.setPen(QPen(Qt::black, 3.6, Qt::SolidLine, Qt::RoundCap));
        p.drawLine(QPointF(2.5, 2.5), QPointF(15.5, 15.5));
        p.setCompositionMode(QPainter::CompositionMode_SourceOver);
        p.setPen(QPen(QColor(0, 0, 0, 255), 1.5, Qt::SolidLine, Qt::RoundCap));
        p.drawLine(QPointF(2.5, 2.5), QPointF(15.5, 15.5));
    } else if (!g.isEmpty()) {
        // a solid disc with the glyph cut out of it (pause keeps its open bars, as before)
        hole(b);
        p.setPen(Qt::NoPen);
        p.setBrush(ink);
        p.drawEllipse(b);
        p.setCompositionMode(QPainter::CompositionMode_Clear);
        badgeGlyph(p, g, b, Qt::black, 0.0);
        p.setCompositionMode(QPainter::CompositionMode_SourceOver);
    }
    auto dot = [&](const QRectF &d) {
        hole(d);
        p.setPen(Qt::NoPen);
        p.setBrush(QColor(0, 0, 0, 255));
        p.drawEllipse(d);
    };
    if (bar.attention) dot(QRectF(12.6, 0.2, 5.2, 5.2));
    if (bar.hot && st != "offline") dot(QRectF(0.4, 13.4, 4.2, 4.2));
    return pm;
}

QIcon menuBarIcon(const Bar &bar) {
    QIcon i;
    for (qreal dpr : {1.0, 2.0}) {
        i.addPixmap(menuBarPixmap(bar, 18, dpr));
        i.addPixmap(menuBarPixmap(bar, 22, dpr));
    }
    i.setIsMask(true);
    return i;
}

// ---- the colour menu bar item ----------------------------------------------------------------
// Same idea as HioneBuild's: a ring that reads at a glance, an outline so it sits on any
// wallpaper behind a translucent bar, animation only while something runs. Different marks:
// k2ctl's five-colour spectrum fills the ring (the dashboard's stripe), the glyph is the nozzle
// with its filament bead, and the states use the dashboard's palette.

static const QColor kSpectrum[5] = {QColor("#ff4d6d"), QColor("#ffb000"), QColor("#3ddc84"), QColor("#2b8cff"), QColor("#b56cff")};
static const QColor kHeatLow("#fbbf24"), kHeatHigh("#ff5a36");

static QColor stateColor(const QString &st) {
    if (st == "paused" || st == "pausing" || st == "resuming") return QColor("#fbbf24");
    if (st == "error" || st == "cancelling" || st == "cancelled" || st == "klipper" || st == "fault") return QColor("#f87171");
    if (st == "complete") return QColor("#34d399");
    if (st == "offline") return QColor("#8e8e93");
    if (st == "heating") return QColor("#fb923c");
    if (st == "cooling") return QColor("#60a5fa");
    if (st == "busy") return QColor("#b56cff");
    return QColor("#22d3ee"); // idle, setup, printing: the accent
}

// the spectrum from 12 o'clock clockwise over `span` of the circle, then back to the start
static QConicalGradient spectrumSweep(const QPointF &c, double span) {
    QConicalGradient g(c, 90); // Qt's conical gradient runs counter-clockwise from the start angle
    span = qBound(0.03, span, 1.0);
    for (int i = 0; i < 5; ++i) g.setColorAt(qMax(0.0, 1.0 - span * (i / 4.0)), kSpectrum[i]);
    if (span < 0.999) g.setColorAt(qMax(0.0, 1.0 - span - 0.0001), kSpectrum[4]);
    g.setColorAt(0.0, kSpectrum[0]);
    g.setColorAt(1.0, kSpectrum[0]);
    return g;
}

// amber at 12 o'clock to hot orange-red at the end of the filled span
static QConicalGradient heatSweep(const QPointF &c, double span) {
    QConicalGradient g(c, 90);
    span = qBound(0.03, span, 1.0);
    g.setColorAt(0.0, kHeatHigh);
    g.setColorAt(qMax(0.0, 1.0 - span), kHeatHigh);
    g.setColorAt(1.0, kHeatLow);
    return g;
}

QPixmap menuBarColorPixmap(const Bar &bar, double phase, bool darkBar, int size, qreal dpr) {
    QPixmap pm(QSize(size, size) * dpr);
    pm.setDevicePixelRatio(dpr);
    pm.fill(Qt::transparent);
    QPainter p(&pm);
    p.setRenderHint(QPainter::Antialiasing);
    p.scale(size / 18.0, size / 18.0);
    const QString &st = bar.look;
    const QColor ink = darkBar ? QColor(245, 245, 247) : QColor(29, 29, 31);
    const QColor outline = darkBar ? QColor(0, 0, 0, 150) : QColor(255, 255, 255, 190);
    const QColor sc = stateColor(st);
    const QPointF c(9, 9);
    const QRectF rr(1.4, 1.4, 15.2, 15.2);
    auto stroke = [&](const QBrush &b, double w, double startDeg, double spanDeg) {
        p.setBrush(Qt::NoBrush);
        p.setPen(QPen(outline, w + 1.1, Qt::SolidLine, Qt::RoundCap));
        if (spanDeg >= 359.9) p.drawEllipse(rr);
        else p.drawArc(rr, int(startDeg * 16), int(-spanDeg * 16));
        p.setPen(QPen(b, w, Qt::SolidLine, Qt::RoundCap));
        if (spanDeg >= 359.9) p.drawEllipse(rr);
        else p.drawArc(rr, int(startDeg * 16), int(-spanDeg * 16));
    };
    // a light at the end of a filled arc
    auto head = [&](double frac, const QColor &col, double radius) {
        const double a = qDegreesToRadians(90.0 - frac * 360.0);
        const QPointF h(c.x() + 7.6 * std::cos(a), c.y() - 7.6 * std::sin(a));
        QRadialGradient glow(h, radius);
        glow.setColorAt(0, col);
        QColor clear = col;
        clear.setAlpha(0);
        glow.setColorAt(1, clear);
        p.setPen(Qt::NoPen);
        p.setBrush(glow);
        p.drawEllipse(h, radius, radius);
    };
    // a comet going round: a fading arc of `len` degrees in the given colours
    auto comet = [&](const QColor &from, const QColor &to, double len, double speed) {
        const double start = 90 - std::fmod(phase * speed, 1.0) * 360;
        QConicalGradient g(c, start);
        QColor tail = to;
        tail.setAlpha(40);
        g.setColorAt(0.0, from);
        g.setColorAt(1.0 - len / 360.0, tail);
        g.setColorAt(1.0, from);
        stroke(QBrush(g), 2.1, start, len);
    };
    // the track: faint, in the state colour
    QColor track = sc;
    track.setAlphaF(st == "idle" || st == "fault" ? 0.35 : 0.28);
    p.setBrush(Qt::NoBrush);
    p.setPen(QPen(outline, 2.8));
    p.drawEllipse(rr);
    p.setPen(QPen(track, 1.9));
    p.drawEllipse(rr);
    const double pulse = 0.5 + 0.5 * std::sin(phase * 2 * M_PI * 2);
    if (st == "printing") {
        if (bar.progress >= 0) {
            const double v = qBound(0.04, bar.progress, 1.0);
            stroke(QBrush(spectrumSweep(c, v)), 2.1, 90, v * 360);
            // a light that runs along the filled part while the print is alive
            head(v * phase, QColor(255, 255, 255, 190), 2.3);
        } else {
            comet(kSpectrum[0], kSpectrum[3], 110, 1.0);
        }
    } else if (st == "heating" || (st == "setup" && bar.glyph == "flame" && bar.progress >= 0)) {
        // the heater coming up: amber to red over actual/target, the end breathing
        const double v = qBound(0.04, bar.progress < 0 ? 0.04 : bar.progress, 1.0);
        stroke(QBrush(heatSweep(c, v)), 2.1, 90, v * 360);
        head(v, QColor(255, 220, 160, int(110 + 120 * pulse)), 2.6);
    } else if (st == "setup") {
        comet(kSpectrum[3], kSpectrum[2], 130, 1.0);
        if (bar.progress >= 0) stroke(QBrush(QColor(34, 211, 238, 150)), 1.2, 90, qBound(0.02, bar.progress, 1.0) * 360);
    } else if (st == "busy") {
        comet(QColor("#b56cff"), QColor("#2b8cff"), 120, 1.0);
        if (bar.progress >= 0) stroke(QBrush(QColor(181, 108, 255, 150)), 1.2, 90, qBound(0.02, bar.progress, 1.0) * 360);
    } else if (st == "cooling") {
        comet(QColor("#60a5fa"), QColor("#a5f3fc"), 120, 0.5);
    } else if (st == "pausing" || st == "resuming") {
        comet(QColor("#fbbf24"), st == "resuming" ? kSpectrum[2] : QColor("#fbbf24"), 140, st == "resuming" ? 1.0 : 0.6);
    } else if (st == "cancelling") {
        comet(QColor("#f87171"), QColor("#f87171"), 140, 0.6);
    } else if (st == "klipper" && bar.glyph == "dots") {
        comet(QColor("#8e8e93"), QColor("#8e8e93"), 120, 0.6);
    } else if (st != "idle" && st != "fault") {
        stroke(QBrush(sc), 2.0, 90, 360);
    }
    // the nozzle, in the bar's ink with the outline, and its filament bead
    const double k = 0.62;
    QPainterPath noz = nozzlePath(9, 3.0, k * 1.05);
    QColor glyph = ink;
    if (st == "offline") glyph.setAlphaF(0.45);
    p.setPen(QPen(outline, 1.4));
    p.setBrush(glyph);
    p.drawPath(noz);
    QColor bead = st == "printing" ? kSpectrum[int(phase * 5) % 5] : (st == "offline" ? QColor("#8e8e93") : sc);
    if (st == "printing") bead = bead.lighter(110 + int(40 * std::sin(phase * 2 * M_PI)));
    if (st == "heating" || (st == "setup" && bar.glyph == "flame")) bead = QColor(kHeatHigh).lighter(100 + int(40 * pulse));
    p.setPen(QPen(outline, 0.9));
    p.setBrush(bead);
    p.drawEllipse(QPointF(9, 12.9), 1.25, 1.25);
    auto badgeDisc = [&](const QRectF &b, const QColor &col) {
        QLinearGradient lg(b.topLeft(), b.bottomRight());
        lg.setColorAt(0, col.lighter(115));
        lg.setColorAt(1, col.darker(120));
        p.setPen(QPen(outline, 1.0));
        p.setBrush(lg);
        p.drawEllipse(b);
    };
    const QRectF b(10.2, 10.2, 7.6, 7.6);
    const QString g = badgeFor(bar);
    if (st == "offline") {
        p.setPen(QPen(outline, 3.0, Qt::SolidLine, Qt::RoundCap));
        p.drawLine(QPointF(3, 3), QPointF(15, 15));
        p.setPen(QPen(QColor("#8e8e93"), 1.6, Qt::SolidLine, Qt::RoundCap));
        p.drawLine(QPointF(3, 3), QPointF(15, 15));
    } else if (!g.isEmpty()) {
        QColor disc = sc, gink = QColor(8, 20, 28);
        if (g == "ask") {
            // a routine waits for the person: amber, blinking
            disc = QColor("#fbbf24");
            disc.setAlphaF(0.55 + 0.45 * pulse);
            gink = QColor(30, 20, 0);
        } else if (st == "error" || st == "fault" || st == "klipper" || st == "cancelling" || st == "cancelled") {
            gink = Qt::white;
            if (g == "dots") disc = QColor("#8e8e93");
        } else if (st == "paused" || st == "pausing" || st == "resuming") {
            gink = QColor(30, 20, 0);
        } else if (st == "complete") {
            gink = QColor(2, 40, 28);
        } else if (st == "heating" || g == "flame") {
            disc = QColor("#fb923c");
            gink = QColor(40, 12, 0);
        } else if (st == "busy") {
            gink = Qt::white;
        }
        badgeDisc(b, disc);
        badgeGlyph(p, g, b.adjusted(0.5, 0.5, -0.5, -0.5), gink, phase);
    }
    if (bar.attention) badgeDisc(QRectF(12.4, 0.2, 5.4, 5.4), QColor("#f87171"));
    if (bar.light && st != "offline") badgeDisc(QRectF(0.3, 0.3, 4.4, 4.4), QColor("#f5c542"));
    if (bar.hot && st != "offline") badgeDisc(QRectF(0.3, 13.3, 4.4, 4.4), QColor("#fb923c"));
    return pm;
}

QIcon menuBarColorIcon(const Bar &bar, double phase, bool darkBar) {
    QIcon i;
    for (qreal dpr : {1.0, 2.0, 3.0}) {
        i.addPixmap(menuBarColorPixmap(bar, phase, darkBar, 18, dpr));
        i.addPixmap(menuBarColorPixmap(bar, phase, darkBar, 22, dpr));
    }
    return i;
}

} // namespace Symbols
