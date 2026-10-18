#include "client.h"

#include <QJsonDocument>
#include <QNetworkReply>
#include <QNetworkRequest>

ApiClient::ApiClient(QObject *parent) : QObject(parent) {}

void ApiClient::configure(const QString &server) {
    QString s = server.trimmed();
    while (s.endsWith('/')) s.chop(1);
    if (!s.isEmpty() && !s.contains("://")) s.prepend("http://");
    m_base = QUrl(s);
    m_nam.clearConnectionCache();
}

QUrl ApiClient::url(const QString &path) const {
    QUrl u = m_base;
    const int q = path.indexOf('?');
    u.setPath(q < 0 ? path : path.left(q));
    if (q >= 0) u.setQuery(path.mid(q + 1));
    return u;
}

QNetworkRequest ApiClient::request(const QString &path, int timeoutMs) const {
    QNetworkRequest req(url(path));
    req.setTransferTimeout(timeoutMs);
    req.setAttribute(QNetworkRequest::RedirectPolicyAttribute, QNetworkRequest::NoLessSafeRedirectPolicy);
    req.setRawHeader("Accept", "application/json, */*");
    return req;
}

QString ApiClient::errorOf(const QJsonValue &v, const QString &fallback) {
    const QString e = v.toObject().value("error").toString();
    return e.isEmpty() ? fallback : e;
}

static bool isHtml(QNetworkReply *r, const QByteArray &data) {
    const QString ct = r->header(QNetworkRequest::ContentTypeHeader).toString();
    return ct.startsWith("text/html") || data.trimmed().startsWith("<!doctype") || data.trimmed().startsWith("<html");
}

void ApiClient::finishJson(QNetworkReply *r, const JsonCb &cb) {
    r->deleteLater();
    const QByteArray data = r->readAll();
    const int code = r->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
    if (code == 200 && isHtml(r, data)) {
        cb(QJsonValue(), "not on this k2ctl (the printer's k2ctl is older than this endpoint)", 404);
        return;
    }
    const QJsonDocument doc = QJsonDocument::fromJson(data);
    if (r->error() != QNetworkReply::NoError || code >= 400) {
        QString e = doc.isObject() ? doc.object().value("error").toString() : QString();
        if (e.isEmpty()) e = r->errorString();
        cb(doc.isObject() ? QJsonValue(doc.object()) : QJsonValue(), e, code ? code : -1);
        return;
    }
    if (doc.isObject()) cb(doc.object(), {}, code);
    else if (doc.isArray()) cb(doc.array(), {}, code);
    else cb(QJsonValue(), "unexpected response from k2ctl", code);
}

void ApiClient::get(const QString &path, JsonCb cb, QObject *ctx, int timeoutMs) {
    if (!configured()) {
        cb(QJsonValue(), "no backend URL (Settings)", 0);
        return;
    }
    QNetworkReply *r = m_nam.get(request(path, timeoutMs));
    connect(r, &QNetworkReply::finished, r, &QObject::deleteLater);
    connect(r, &QNetworkReply::finished, ctx ? ctx : this, [this, r, cb] { finishJson(r, cb); });
}

void ApiClient::post(const QString &path, const QJsonObject &body, JsonCb cb, QObject *ctx, int timeoutMs) {
    if (!configured()) {
        cb(QJsonValue(), "no backend URL (Settings)", 0);
        return;
    }
    QNetworkRequest req = request(path, timeoutMs);
    req.setHeader(QNetworkRequest::ContentTypeHeader, "application/json");
    QNetworkReply *r = m_nam.post(req, QJsonDocument(body).toJson(QJsonDocument::Compact));
    connect(r, &QNetworkReply::finished, r, &QObject::deleteLater);
    connect(r, &QNetworkReply::finished, ctx ? ctx : this, [this, r, cb] { finishJson(r, cb); });
}

void ApiClient::del(const QString &path, JsonCb cb, QObject *ctx) {
    if (!configured()) {
        cb(QJsonValue(), "no backend URL (Settings)", 0);
        return;
    }
    QNetworkReply *r = m_nam.deleteResource(request(path, 20000));
    connect(r, &QNetworkReply::finished, r, &QObject::deleteLater);
    connect(r, &QNetworkReply::finished, ctx ? ctx : this, [this, r, cb] { finishJson(r, cb); });
}

QNetworkReply *ApiClient::getBytes(const QString &path, BytesCb cb, QObject *ctx, int timeoutMs) {
    if (!configured()) {
        cb({}, {}, "no backend URL (Settings)", 0);
        return nullptr;
    }
    QNetworkReply *r = m_nam.get(request(path, timeoutMs));
    connect(r, &QNetworkReply::finished, r, &QObject::deleteLater);
    connect(r, &QNetworkReply::finished, ctx ? ctx : this, [r, cb] {
        r->deleteLater();
        const QByteArray data = r->readAll();
        const int code = r->attribute(QNetworkRequest::HttpStatusCodeAttribute).toInt();
        const QString ct = r->header(QNetworkRequest::ContentTypeHeader).toString();
        if (code == 200 && isHtml(r, data)) {
            cb({}, ct, "not on this k2ctl (the printer's k2ctl is older than this endpoint)", 404);
            return;
        }
        if (r->error() != QNetworkReply::NoError || code >= 400) {
            const QJsonDocument doc = QJsonDocument::fromJson(data);
            QString e = doc.isObject() ? doc.object().value("error").toString() : QString();
            if (e.isEmpty()) e = r->errorString();
            cb({}, ct, e, code ? code : -1);
            return;
        }
        cb(data, ct, {}, code);
    });
    return r;
}
