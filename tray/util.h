#pragma once
#include <QColor>
#include <QDateTime>
#include <QJsonArray>
#include <QJsonObject>
#include <QJsonValue>
#include <QString>

// Durations as h:mm:ss (or m:ss), clock times as 24-hour HH:mm, everywhere.
inline QString fmtDur(qint64 s) {
    if (s < 0) return "-";
    const qint64 h = s / 3600, m = (s % 3600) / 60, sec = s % 60;
    if (h > 0) return QString("%1:%2:%3").arg(h).arg(m, 2, 10, QChar('0')).arg(sec, 2, 10, QChar('0'));
    return QString("%1:%2").arg(m).arg(sec, 2, 10, QChar('0'));
}

// "4h 29m" for ledger rows and estimates.
inline QString fmtHm(double s) {
    if (s <= 0) return "-";
    const int m = int(s / 60 + 0.5);
    return QString("%1h %2m").arg(m / 60).arg(m % 60, 2, 10, QChar('0'));
}

inline QString fmtBytes(double b) {
    if (b < 1024) return QString::number(qint64(b)) + " B";
    if (b < 1024 * 1024) return QString::number(b / 1024, 'f', 1) + " KB";
    if (b < 1024.0 * 1024 * 1024) return QString::number(b / 1024 / 1024, 'f', 1) + " MB";
    return QString::number(b / 1024 / 1024 / 1024, 'f', 1) + " GB";
}

inline QString fmtClock(qint64 secsFromNow) {
    if (secsFromNow < 0) return "-";
    return QDateTime::currentDateTime().addSecs(secsFromNow).toString("HH:mm");
}

inline QString fmtWhen(double unixSecs) {
    if (unixSecs <= 0) return "-";
    return QDateTime::fromSecsSinceEpoch(qint64(unixSecs)).toString("yyyy-MM-dd HH:mm");
}

inline QString fmtAge(const QDateTime &t) {
    if (!t.isValid()) return "-";
    const qint64 s = t.secsTo(QDateTime::currentDateTimeUtc());
    if (s < 5) return "now";
    if (s < 60) return QString("%1 s ago").arg(s);
    if (s < 3600) return QString("%1 min ago").arg(s / 60);
    if (s < 48 * 3600) return QString("%1h%2m ago").arg(s / 3600).arg((s % 3600) / 60, 2, 10, QChar('0'));
    return QString("%1 d ago").arg(s / 86400);
}

inline QDateTime parseTime(const QJsonValue &v) {
    QDateTime t = QDateTime::fromString(v.toString(), Qt::ISODateWithMs);
    if (!t.isValid()) t = QDateTime::fromString(v.toString(), Qt::ISODate);
    return t;
}

inline QString money(double v, const QString &cur) { return cur + QString::number(v, 'f', v > 0 && v < 1 ? 3 : 2); }
inline QString grams(double g) {
    return g >= 1000 ? QString::number(g / 1000, 'f', 2) + " kg" : QString::number(g, 'f', g < 10 ? 1 : 0) + " g";
}
inline QString degrees(double c) { return QString::number(c, 'f', c < 100 ? 1 : 0) + QString::fromUtf8("°"); }

// ---- the printer's job ----------------------------------------------------------------------

inline QJsonObject jobOf(const QJsonObject &status) { return status.value("job").toObject(); }
inline QString jobState(const QJsonObject &status) { return jobOf(status).value("state").toString("standby"); }
inline bool isPrinting(const QString &st) { return st == "printing"; }
inline bool isActiveJob(const QString &st) { return st == "printing" || st == "paused"; }
inline double jobProgress(const QJsonObject &job) {
    const QJsonValue p = job.value("progress");
    return p.isDouble() ? p.toDouble() / 100.0 : -1;
}
inline QString jobFileName(const QJsonObject &job) { return job.value("file").toString().section('/', -1); }
// "tray" from "tray_PLA_4h29m39s.gcode"
inline QString jobTitle(const QJsonObject &job) {
    QString f = jobFileName(job);
    if (f.endsWith(".gcode", Qt::CaseInsensitive)) f.chop(6);
    return f;
}

// Human words for a print state.
inline QString stateText(const QString &st) {
    if (st == "standby" || st.isEmpty()) return "Idle";
    if (st == "printing") return "Printing";
    if (st == "paused") return "Paused";
    if (st == "complete") return "Complete";
    if (st == "cancelled") return "Cancelled";
    if (st == "error") return "Error";
    if (st == "offline") return "Offline";
    return st.left(1).toUpper() + st.mid(1);
}

// ---- the stage: what the printer is doing, worked out once by k2ctl (/api/status "stage") ------

inline QJsonObject stageOf(const QJsonObject &status) { return status.value("stage").toObject(); }
// The stage group (offline, klipper, idle, busy, heating, cooling, setup, printing, pausing,
// paused, resuming, cancelling, cancelled, complete, error, fault). A k2ctl older than the
// field gets the job state instead.
inline QString stageGroup(const QJsonObject &status) {
    const QString g = stageOf(status).value("group").toString();
    if (!g.isEmpty()) return g;
    const QString s = jobState(status);
    return s == "standby" || s.isEmpty() ? QString("idle") : s;
}
// The stage in plain words: "Preheating nozzle 182/230 C", "Printing layer 3/22, 14 %".
inline QString stageLine(const QJsonObject &status) {
    const QString t = stageOf(status).value("text").toString();
    return t.isEmpty() ? stateText(jobState(status)) : t;
}
// The menu bar badge for a stage key (Symbols::Bar::glyph); "" leaves the group's own.
inline QString stageGlyph(const QString &key) {
    if (key.startsWith("preheating") || key.startsWith("heating") || key == "holding" || key == "unclog_heat" || key == "cfs_dry") return "flame";
    if (key == "homing" || key == "macro_homing" || key == "unclog_home" || key == "unclog_move") return "home";
    if (key == "z_calibration" || key == "macro_z_calibration") return "zcal";
    if (key == "probing_bed" || key == "macro_bed_mesh") return "grid";
    if (key.contains("nozzle_clean") || key.contains("nozzle_wipe")) return "wipe";
    if (key == "purge" || key == "prime" || key == "macro_purge" || key == "unclog_purge") return "drop";
    if (key == "cooling_nozzle" || key == "cooling_wait" || key == "unclog_cool_down") return "snow";
    if (key == "prep" || key == "material_check") return "list";
    if (key == "cfs_load" || key == "cfs_preload" || key == "macro_cfs_change") return "load";
    if (key == "cfs_unload") return "unload";
    if (key == "unclog_prompt") return "ask";
    if (key == "unclog_jog" || key == "unclog_pull_out" || key == "unclog_cold_pull") return "jog";
    if (key == "unclog_cut") return "stop";
    if (key == "klipper_startup" || key == "preparing" || key == "macro" || key == "connecting") return "dots";
    if (key.startsWith("klipper")) return "bolt";
    return QString();
}

// Numeric value of a JSON field, accepting numbers-as-strings ("34.710000").
inline bool asNumber(const QJsonValue &v, double *out) {
    if (v.isDouble()) {
        *out = v.toDouble();
        return true;
    }
    if (v.isBool()) {
        *out = v.toBool() ? 1 : 0;
        return true;
    }
    if (v.isString()) {
        bool ok = false;
        const double d = v.toString().trimmed().toDouble(&ok);
        if (ok) {
            *out = d;
            return true;
        }
    }
    return false;
}

// The colours of a CFS slot: the rainbow list, else the one colour.
inline QStringList slotColors(const QJsonObject &slot) {
    QStringList cs;
    for (const QJsonValue &cv : slot.value("colors").toArray())
        if (QColor(cv.toString()).isValid()) cs << cv.toString();
    if (cs.isEmpty() && QColor(slot.value("color").toString()).isValid()) cs << slot.value("color").toString();
    return cs;
}
