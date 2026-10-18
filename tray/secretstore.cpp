#include "secretstore.h"

#include <QDir>
#include <QFile>
#include <QRegularExpression>
#include <QStandardPaths>

static const char *kService = "k2ctl";

// ---- fallback: a 0600 file -------------------------------------------------------------------
static QString fallbackPath(const QString &account) {
    const QString dir = QStandardPaths::writableLocation(QStandardPaths::AppConfigLocation);
    QDir().mkpath(dir);
    QString name = account;
    name.replace(QRegularExpression("[^A-Za-z0-9._-]"), "_");
    return dir + "/secret-" + name;
}
[[maybe_unused]] static bool fileStore(const QString &account, const QString &secret, QString *err) {
    QFile f(fallbackPath(account));
    if (!f.open(QIODevice::WriteOnly | QIODevice::Truncate)) {
        if (err) *err = f.errorString();
        return false;
    }
    f.setPermissions(QFileDevice::ReadOwner | QFileDevice::WriteOwner);
    f.write(secret.toUtf8());
    return true;
}
[[maybe_unused]] static QString fileLoad(const QString &account) {
    QFile f(fallbackPath(account));
    if (!f.open(QIODevice::ReadOnly)) return {};
    return QString::fromUtf8(f.readAll()).trimmed();
}

#if defined(Q_OS_MACOS)
#include <Security/Security.h>

static CFStringRef cf(const QString &s) {
    return CFStringCreateWithCharacters(nullptr, reinterpret_cast<const UniChar *>(s.unicode()), s.size());
}
static CFMutableDictionaryRef query(const QString &account) {
    CFMutableDictionaryRef q = CFDictionaryCreateMutable(nullptr, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    CFStringRef svc = cf(kService), acc = cf(account);
    CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(q, kSecAttrService, svc);
    CFDictionarySetValue(q, kSecAttrAccount, acc);
    CFRelease(svc);
    CFRelease(acc);
    return q;
}
QString SecretStore::backend() { return "macOS Keychain"; }
bool SecretStore::store(const QString &account, const QString &secret, QString *err) {
    remove(account);
    CFMutableDictionaryRef q = query(account);
    const QByteArray b = secret.toUtf8();
    CFDataRef data = CFDataCreate(nullptr, reinterpret_cast<const UInt8 *>(b.constData()), b.size());
    CFStringRef label = cf("K2ctl secret (" + account + ")");
    CFDictionarySetValue(q, kSecValueData, data);
    CFDictionarySetValue(q, kSecAttrLabel, label);
    const OSStatus st = SecItemAdd(q, nullptr);
    CFRelease(data);
    CFRelease(label);
    CFRelease(q);
    if (st != errSecSuccess && err) *err = QString("Keychain error %1").arg(st);
    return st == errSecSuccess;
}
QString SecretStore::load(const QString &account, QString *err) {
    CFMutableDictionaryRef q = query(account);
    CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
    CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
    CFTypeRef out = nullptr;
    const OSStatus st = SecItemCopyMatching(q, &out);
    CFRelease(q);
    if (st != errSecSuccess || !out) {
        if (err && st != errSecItemNotFound) *err = QString("Keychain error %1").arg(st);
        return {};
    }
    CFDataRef d = static_cast<CFDataRef>(out);
    const QString s = QString::fromUtf8(reinterpret_cast<const char *>(CFDataGetBytePtr(d)), CFDataGetLength(d));
    CFRelease(out);
    return s;
}
bool SecretStore::remove(const QString &account) {
    CFMutableDictionaryRef q = query(account);
    const OSStatus st = SecItemDelete(q);
    CFRelease(q);
    return st == errSecSuccess;
}

#elif defined(Q_OS_WIN)
#include <windows.h>
#include <wincred.h>

static std::wstring target(const QString &account) { return (QString(kService) + ":" + account).toStdWString(); }
QString SecretStore::backend() { return "Windows Credential Manager"; }
bool SecretStore::store(const QString &account, const QString &secret, QString *err) {
    const std::wstring t = target(account), user = account.toStdWString();
    const QByteArray b = secret.toUtf8();
    CREDENTIALW c{};
    c.Type = CRED_TYPE_GENERIC;
    c.TargetName = const_cast<wchar_t *>(t.c_str());
    c.UserName = const_cast<wchar_t *>(user.c_str());
    c.CredentialBlobSize = DWORD(b.size());
    c.CredentialBlob = reinterpret_cast<LPBYTE>(const_cast<char *>(b.constData()));
    c.Persist = CRED_PERSIST_LOCAL_MACHINE;
    if (!CredWriteW(&c, 0)) {
        if (err) *err = QString("CredWrite error %1").arg(GetLastError());
        return false;
    }
    return true;
}
QString SecretStore::load(const QString &account, QString *err) {
    const std::wstring t = target(account);
    PCREDENTIALW c = nullptr;
    if (!CredReadW(t.c_str(), CRED_TYPE_GENERIC, 0, &c)) {
        if (err && GetLastError() != ERROR_NOT_FOUND) *err = QString("CredRead error %1").arg(GetLastError());
        return {};
    }
    const QString s = QString::fromUtf8(reinterpret_cast<const char *>(c->CredentialBlob), int(c->CredentialBlobSize));
    CredFree(c);
    return s;
}
bool SecretStore::remove(const QString &account) {
    const std::wstring t = target(account);
    return CredDeleteW(t.c_str(), CRED_TYPE_GENERIC, 0);
}

#else
// Linux and other Unix: libsecret through dlopen, so the binary runs without it.
#include <QLibrary>

namespace {
typedef struct { const char *name; int type; } Attr;
struct Schema {
    const char *name;
    int flags;
    Attr attributes[32];
    int reserved;
    void *reserved1, *reserved2, *reserved3, *reserved4, *reserved5, *reserved6, *reserved7;
};
using StoreFn = int (*)(const Schema *, const char *, const char *, const char *, void *, void **, ...);
using LookupFn = char *(*)(const Schema *, void *, void **, ...);
using ClearFn = int (*)(const Schema *, void *, void **, ...);
using FreeFn = void (*)(char *);
using ErrFreeFn = void (*)(void *);

struct Lib {
    QLibrary lib{"libsecret-1", 0};
    StoreFn storeSync = nullptr;
    LookupFn lookupSync = nullptr;
    ClearFn clearSync = nullptr;
    FreeFn passwordFree = nullptr;
    ErrFreeFn errorFree = nullptr;
    bool ok = false;
    Lib() {
        if (!lib.load()) return;
        storeSync = reinterpret_cast<StoreFn>(lib.resolve("secret_password_store_sync"));
        lookupSync = reinterpret_cast<LookupFn>(lib.resolve("secret_password_lookup_sync"));
        clearSync = reinterpret_cast<ClearFn>(lib.resolve("secret_password_clear_sync"));
        passwordFree = reinterpret_cast<FreeFn>(lib.resolve("secret_password_free"));
        QLibrary glib("libglib-2.0", 0);
        if (glib.load()) errorFree = reinterpret_cast<ErrFreeFn>(glib.resolve("g_error_free"));
        ok = storeSync && lookupSync && clearSync && passwordFree;
    }
};
Lib &secretLib() {
    static Lib l;
    return l;
}
// SECRET_SCHEMA_DONT_MATCH_NAME (2): secret-tool lookup service k2ctl account NAME finds it.
const Schema kSchema = {"com.falcontechnix.K2ctl", 2, {{"service", 0}, {"account", 0}, {nullptr, 0}}, 0,
                        nullptr, nullptr, nullptr, nullptr, nullptr, nullptr, nullptr};
// A usable Secret Service needs a session bus; probing once with a lookup tells.
bool secretServiceUsable() {
    static int usable = -1;
    if (usable >= 0) return usable;
    Lib &l = secretLib();
    if (!l.ok || qEnvironmentVariableIsEmpty("DBUS_SESSION_BUS_ADDRESS")) return usable = 0;
    void *gerr = nullptr;
    char *p = l.lookupSync(&kSchema, nullptr, &gerr, "service", kService, "account", "__probe__", nullptr);
    if (p) l.passwordFree(p);
    if (gerr) {
        if (l.errorFree) l.errorFree(gerr);
        return usable = 0;
    }
    return usable = 1;
}
} // namespace

QString SecretStore::backend() { return secretServiceUsable() ? "Secret Service" : "file"; }
bool SecretStore::store(const QString &account, const QString &secret, QString *err) {
    if (!secretServiceUsable()) return fileStore(account, secret, err);
    Lib &l = secretLib();
    void *gerr = nullptr;
    const QByteArray a = account.toUtf8(), s = secret.toUtf8(), label = ("K2ctl secret (" + account + ")").toUtf8();
    const int ok = l.storeSync(&kSchema, "default", label.constData(), s.constData(), nullptr, &gerr,
                               "service", kService, "account", a.constData(), nullptr);
    if (gerr) {
        if (l.errorFree) l.errorFree(gerr);
        if (err) *err = "Secret Service refused the secret";
        return false;
    }
    return ok;
}
QString SecretStore::load(const QString &account, QString *err) {
    if (!secretServiceUsable()) return fileLoad(account);
    Lib &l = secretLib();
    void *gerr = nullptr;
    const QByteArray a = account.toUtf8();
    char *p = l.lookupSync(&kSchema, nullptr, &gerr, "service", kService, "account", a.constData(), nullptr);
    if (gerr) {
        if (l.errorFree) l.errorFree(gerr);
        if (err) *err = "Secret Service lookup failed";
    }
    if (!p) return {};
    const QString s = QString::fromUtf8(p);
    l.passwordFree(p);
    return s;
}
bool SecretStore::remove(const QString &account) {
    QFile::remove(fallbackPath(account));
    if (!secretServiceUsable()) return true;
    Lib &l = secretLib();
    void *gerr = nullptr;
    const QByteArray a = account.toUtf8();
    l.clearSync(&kSchema, nullptr, &gerr, "service", kService, "account", a.constData(), nullptr);
    if (gerr && l.errorFree) l.errorFree(gerr);
    return true;
}
#endif
