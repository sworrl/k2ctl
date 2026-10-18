#pragma once
#include <QJsonArray>
#include <QJsonObject>
#include <QNetworkAccessManager>
#include <QObject>
#include <QUrl>
#include <functional>

class QNetworkReply;

// Client for the k2ctl API: plain http on the LAN, no auth. Every callback gets the parsed JSON,
// an error string (empty on success) and the HTTP status, so a 409 with a body (CFS refusals)
// can be told from a transport failure. An endpoint the printer's k2ctl does not have yet
// answers with the dashboard's index.html; that is reported as "not on this k2ctl" (code 404).
class ApiClient : public QObject {
    Q_OBJECT
public:
    using JsonCb = std::function<void(const QJsonValue &result, const QString &error, int code)>;
    using BytesCb = std::function<void(const QByteArray &data, const QString &contentType, const QString &error, int code)>;

    explicit ApiClient(QObject *parent = nullptr);
    void configure(const QString &server);
    bool configured() const { return !m_base.isEmpty(); }
    QUrl baseUrl() const { return m_base; }
    QString server() const { return m_base.toString(); }
    // an absolute URL for a path (with query) on the backend
    QUrl url(const QString &path) const;

    // ctx: the callback is dropped if ctx is gone by the time the reply arrives (closed page).
    void get(const QString &path, JsonCb cb, QObject *ctx = nullptr, int timeoutMs = 10000);
    void post(const QString &path, const QJsonObject &body, JsonCb cb, QObject *ctx = nullptr, int timeoutMs = 30000);
    void del(const QString &path, JsonCb cb, QObject *ctx = nullptr);
    // GET raw bytes (images, gcode). Big files get a long timeout.
    QNetworkReply *getBytes(const QString &path, BytesCb cb, QObject *ctx = nullptr, int timeoutMs = 20000);

    static QString errorOf(const QJsonValue &v, const QString &fallback);

private:
    QNetworkRequest request(const QString &path, int timeoutMs) const;
    void finishJson(QNetworkReply *r, const JsonCb &cb);
    QUrl m_base;
    QNetworkAccessManager m_nam;
};
