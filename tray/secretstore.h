#pragma once
#include <QString>

// Secrets live in the OS keychain: macOS Keychain, Windows Credential Manager, the Secret
// Service (libsecret, loaded at run time) on Linux. Service "k2ctl", account = a name such as
// the backend URL. Without a keychain it falls back to a 0600 file in the config dir and says
// so (backend() returns "file"). k2ctl's LAN API has no token today; this is where one goes the
// day it does, and where a relay pairing key would be kept if it ever lived on this side.
namespace SecretStore {
bool store(const QString &account, const QString &secret, QString *err);
QString load(const QString &account, QString *err = nullptr);
bool remove(const QString &account);
QString backend(); // "macOS Keychain", "Windows Credential Manager", "Secret Service", "file"
}
