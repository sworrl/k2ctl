// feedwatch: filament motion sensor for the K2 feed watchdog.
//
// Measures how much filament actually moved and posts the cumulative length to k2core
// (detector D2) once a second, and at once when the runout switch changes:
//
//   POST http://<printer>:7125/server/extensions/request
//   {"agent":"k2core","method":"k2core_feed_evidence",
//    "arguments":{"source":"esp32:<id>","kind":"counter","mm":<cumulative>,"runout":<bool>,"ts":<unix s>}}
//
// Inputs (one per device, chosen in the setup portal or on the settings page):
//   pulse   BTT SFS v2 style motion output: the pin toggles every few mm of filament.
//           Every edge counts mm_per_edge (default 2.88). No direction, so retractions add.
//   as5600  AS5600 magnetic encoder over I2C on a wheel the filament turns. The 12-bit
//           angle is unwrapped into a signed turn count, so retractions subtract.
// Either can also have a runout switch (pin -1 = none).
//
// The counter restarts at 0 when the board boots. k2core works on changes between posts.

#include <Arduino.h>
#include <ArduinoOTA.h>
#include <ESPmDNS.h>
#include <HTTPClient.h>
#include <Preferences.h>
#include <Update.h>
#include <WebServer.h>
#include <WiFi.h>
#include <WiFiManager.h>
#include <Wire.h>
#include <time.h>

#ifndef FW_VERSION
#define FW_VERSION "dev"
#endif
#ifndef FW_DEFAULT_INPUT
#define FW_DEFAULT_INPUT 0
#endif
#ifndef FW_PIN_MOTION
#define FW_PIN_MOTION 27
#endif
#ifndef FW_PIN_RUNOUT
#define FW_PIN_RUNOUT 26
#endif
#ifndef FW_PIN_SDA
#define FW_PIN_SDA 21
#endif
#ifndef FW_PIN_SCL
#define FW_PIN_SCL 22
#endif
#ifndef FW_PIN_BUTTON
#define FW_PIN_BUTTON 0
#endif

enum Input { IN_PULSE = 0, IN_AS5600 = 1 };

// ---- settings (Preferences namespace "feedwatch")

struct Cfg {
  char host[64] = "";               // printer IP or name
  uint16_t port = 7125;             // Moonraker
  char method[48] = "k2core_feed_evidence";
  char agent[24] = "k2core";
  char apikey[64] = "";             // Moonraker API key, if it wants one
  char id[24] = "";                 // posted as esp32:<id>; default from the MAC
  uint8_t input = FW_DEFAULT_INPUT; // Input
  int8_t pinMotion = FW_PIN_MOTION;
  int8_t pinRunout = FW_PIN_RUNOUT; // -1 = no runout switch
  bool runoutHigh = true;           // true: pin HIGH (switch open, pull-up) means runout
  float mmPerEdge = 2.88f;
  int8_t pinSda = FW_PIN_SDA;
  int8_t pinScl = FW_PIN_SCL;
  float wheelMm = 11.0f;            // wheel diameter where the filament touches it
  bool encInvert = false;           // flip the AS5600 direction
  float scale = 1.0f;               // calibration factor on top of the above
  uint16_t intervalMs = 1000;
  char adminPass[32] = "";          // OTA and settings page; empty = open on the LAN
} cfg;

Preferences prefs;

static void sanitizeId(char *s) {
  for (char *p = s; *p; p++) {
    char c = *p;
    if (!(isalnum((unsigned char)c) || c == '-' || c == '_')) *p = '-';
  }
}

static void loadCfg() {
  prefs.begin("feedwatch", true);
  prefs.getString("host", cfg.host, sizeof cfg.host);
  cfg.port = prefs.getUShort("port", cfg.port);
  if (prefs.isKey("method")) prefs.getString("method", cfg.method, sizeof cfg.method);
  if (prefs.isKey("agent")) prefs.getString("agent", cfg.agent, sizeof cfg.agent);
  prefs.getString("apikey", cfg.apikey, sizeof cfg.apikey);
  prefs.getString("id", cfg.id, sizeof cfg.id);
  cfg.input = prefs.getUChar("input", cfg.input);
  cfg.pinMotion = prefs.getChar("p_motion", cfg.pinMotion);
  // an AS5600 build has no runout switch unless one is set: a floating pull-up would read "runout"
  if (cfg.input == IN_AS5600 && !prefs.isKey("p_runout")) cfg.pinRunout = -1;
  cfg.pinRunout = prefs.getChar("p_runout", cfg.pinRunout);
  cfg.runoutHigh = prefs.getBool("run_high", cfg.runoutHigh);
  cfg.mmPerEdge = prefs.getFloat("mm_edge", cfg.mmPerEdge);
  cfg.pinSda = prefs.getChar("p_sda", cfg.pinSda);
  cfg.pinScl = prefs.getChar("p_scl", cfg.pinScl);
  cfg.wheelMm = prefs.getFloat("wheel_mm", cfg.wheelMm);
  cfg.encInvert = prefs.getBool("enc_inv", cfg.encInvert);
  cfg.scale = prefs.getFloat("scale", cfg.scale);
  cfg.intervalMs = prefs.getUShort("interval", cfg.intervalMs);
  prefs.getString("admin", cfg.adminPass, sizeof cfg.adminPass);
  prefs.end();
  if (!cfg.id[0]) {
    uint64_t mac = ESP.getEfuseMac();
    snprintf(cfg.id, sizeof cfg.id, "fw%06x", (unsigned)(mac >> 24) & 0xffffff);
  }
  sanitizeId(cfg.id);
  if (cfg.input > IN_AS5600) cfg.input = IN_PULSE;
  if (cfg.mmPerEdge <= 0) cfg.mmPerEdge = 2.88f;
  if (cfg.wheelMm <= 0) cfg.wheelMm = 11.0f;
  if (cfg.scale <= 0) cfg.scale = 1.0f;
  if (cfg.intervalMs < 250) cfg.intervalMs = 1000;
}

static void saveCfg() {
  prefs.begin("feedwatch", false);
  prefs.putString("host", cfg.host);
  prefs.putUShort("port", cfg.port);
  prefs.putString("method", cfg.method);
  prefs.putString("agent", cfg.agent);
  prefs.putString("apikey", cfg.apikey);
  prefs.putString("id", cfg.id);
  prefs.putUChar("input", cfg.input);
  prefs.putChar("p_motion", cfg.pinMotion);
  prefs.putChar("p_runout", cfg.pinRunout);
  prefs.putBool("run_high", cfg.runoutHigh);
  prefs.putFloat("mm_edge", cfg.mmPerEdge);
  prefs.putChar("p_sda", cfg.pinSda);
  prefs.putChar("p_scl", cfg.pinScl);
  prefs.putFloat("wheel_mm", cfg.wheelMm);
  prefs.putBool("enc_inv", cfg.encInvert);
  prefs.putFloat("scale", cfg.scale);
  prefs.putUShort("interval", cfg.intervalMs);
  prefs.putString("admin", cfg.adminPass);
  prefs.end();
}

// ---- sensing

static portMUX_TYPE mux = portMUX_INITIALIZER_UNLOCKED;
static volatile uint32_t edges = 0;
static volatile uint32_t lastEdgeUs = 0;
static int64_t encTicks = 0;     // unwrapped AS5600 counts, 4096 per turn
static int lastRaw = -1;
static bool encOk = false;
static uint8_t encStatus = 0;     // AS5600 STATUS: bit5 magnet detected, bit4 too weak, bit3 too strong
static uint32_t encErrors = 0;
static volatile bool runout = false;
static bool runoutSeen = false;   // a runout pin is configured and has been read

static const uint32_t EDGE_DEBOUNCE_US = 1000;
static const uint8_t AS5600_ADDR = 0x36;

static void IRAM_ATTR onEdge() {
  uint32_t now = micros();
  if (now - lastEdgeUs < EDGE_DEBOUNCE_US) return;
  lastEdgeUs = now;
  edges++;
}

static bool as5600Read(uint8_t reg, uint8_t *buf, size_t n) {
  Wire.beginTransmission(AS5600_ADDR);
  Wire.write(reg);
  if (Wire.endTransmission(false) != 0) return false;
  if (Wire.requestFrom((int)AS5600_ADDR, (int)n) != (int)n) return false;
  for (size_t i = 0; i < n; i++) buf[i] = Wire.read();
  return true;
}

// sampler runs every 5 ms in its own task so HTTP and the web page never stall it.
// At 5 ms a half turn is only missed above ~1 m/s of filament on an 11 mm wheel.
static void samplerTask(void *) {
  TickType_t last = xTaskGetTickCount();
  uint32_t n = 0;
  bool runPrev = false;
  uint8_t runStable = 0;
  for (;;) {
    if (cfg.input == IN_AS5600) {
      uint8_t b[2];
      if (as5600Read(0x0C, b, 2)) {  // RAW ANGLE
        int raw = ((b[0] & 0x0F) << 8) | b[1];
        if (lastRaw >= 0) {
          int d = raw - lastRaw;
          if (d > 2048) d -= 4096;
          if (d < -2048) d += 4096;
          portENTER_CRITICAL(&mux);
          encTicks += d;
          portEXIT_CRITICAL(&mux);
        }
        lastRaw = raw;
        encOk = true;
      } else {
        encOk = false;
        encErrors++;
      }
      if (n % 200 == 0) {  // once a second
        uint8_t s;
        if (as5600Read(0x0B, &s, 1)) encStatus = s;
      }
    }
    if (cfg.pinRunout >= 0) {  // 50 ms debounce
      bool r = (digitalRead(cfg.pinRunout) == HIGH) == cfg.runoutHigh;
      if (r == runPrev) {
        if (runStable < 10) runStable++;
      } else {
        runStable = 0;
        runPrev = r;
      }
      if (runStable == 10 && (!runoutSeen || r != runout)) {
        runout = r;
        runoutSeen = true;
      }
    }
    n++;
    vTaskDelayUntil(&last, pdMS_TO_TICKS(5));
  }
}

static double measuredMm() {
  if (cfg.input == IN_PULSE) return (double)edges * cfg.mmPerEdge * cfg.scale;
  portENTER_CRITICAL(&mux);
  int64_t t = encTicks;
  portEXIT_CRITICAL(&mux);
  double mm = (double)t / 4096.0 * PI * cfg.wheelMm * cfg.scale;
  return cfg.encInvert ? -mm : mm;
}

static double tripZero = 0;  // the status page's "zero" button, for calibration only

static void startSensing() {
  if (cfg.input == IN_PULSE && cfg.pinMotion >= 0) {
    pinMode(cfg.pinMotion, INPUT_PULLUP);
    attachInterrupt(digitalPinToInterrupt(cfg.pinMotion), onEdge, CHANGE);
  }
  if (cfg.input == IN_AS5600) Wire.begin(cfg.pinSda, cfg.pinScl, 400000);
  if (cfg.pinRunout >= 0) pinMode(cfg.pinRunout, INPUT_PULLUP);
  xTaskCreate(samplerTask, "sampler", 3072, nullptr, 3, nullptr);
}

// ---- posting

struct {
  uint32_t ok = 0, fail = 0;
  int lastCode = 0;
  String lastErr;
  uint32_t lastOkMs = 0;
  uint8_t failStreak = 0;
  uint32_t nextMs = 0;
  bool tried = false, triedRunout = false;         // runout value last posted at once
  bool delivered = false, deliveredRunout = false; // runout value the printer has
} post;

static WiFiClient httpConn;

static bool sendEvidence() {
  if (!cfg.host[0] || WiFi.status() != WL_CONNECTED) return false;
  char url[128];
  snprintf(url, sizeof url, "http://%s:%u/server/extensions/request", cfg.host, cfg.port);
  char body[320];
  int n = snprintf(body, sizeof body,
                   "{\"agent\":\"%s\",\"method\":\"%s\",\"arguments\":{\"source\":\"esp32:%s\","
                   "\"kind\":\"counter\",\"mm\":%.2f",
                   cfg.agent, cfg.method, cfg.id, measuredMm());
  if (runoutSeen) n += snprintf(body + n, sizeof body - n, ",\"runout\":%s", runout ? "true" : "false");
  time_t now = time(nullptr);
  if (now > 1700000000) n += snprintf(body + n, sizeof body - n, ",\"ts\":%ld", (long)now);
  snprintf(body + n, sizeof body - n, "}}");

  HTTPClient http;
  http.setConnectTimeout(800);
  http.setTimeout(1500);
  http.setReuse(true);
  if (!http.begin(httpConn, url)) return false;
  http.addHeader("Content-Type", "application/json");
  if (cfg.apikey[0]) http.addHeader("X-Api-Key", cfg.apikey);
  int code = http.POST((uint8_t *)body, strlen(body));
  post.lastCode = code;
  bool good = code == 200;
  if (!good) post.lastErr = code < 0 ? HTTPClient::errorToString(code) : http.getString().substring(0, 160);
  http.end();
  return good;
}

// pumpPost posts on the interval, at once on a runout change, and backs off up to 10 s
// while the printer does not answer. One log line when it goes away and one when it comes back.
static void pumpPost() {
  uint32_t now = millis();
  bool r = runout;
  bool urgent = runoutSeen && (!post.tried || r != post.triedRunout);
  if (!urgent && (int32_t)(now - post.nextMs) < 0) return;
  post.tried = runoutSeen;
  post.triedRunout = r;
  if (sendEvidence()) {
    if (post.failStreak >= 3) Serial.printf("printer answering again after %u failed posts\n", post.failStreak);
    post.ok++;
    post.lastOkMs = now;
    post.failStreak = 0;
    post.delivered = runoutSeen;
    post.deliveredRunout = r;
    post.nextMs = now + cfg.intervalMs;
    return;
  }
  post.fail++;
  if (post.failStreak < 255) post.failStreak++;
  if (post.failStreak == 3)
    Serial.printf("printer not answering (%d %s), retrying quietly\n", post.lastCode, post.lastErr.c_str());
  uint32_t back = (uint32_t)cfg.intervalMs << (post.failStreak > 4 ? 4 : post.failStreak);
  if (back > 10000) back = 10000;
  // an undelivered runout change keeps retrying at the normal pace
  if (runoutSeen && (!post.delivered || r != post.deliveredRunout)) back = cfg.intervalMs;
  post.nextMs = now + back;
}

// ---- web page, settings, OTA

WebServer web(80);
char mdnsName[40];

static bool authed() {
  if (!cfg.adminPass[0]) return true;
  if (web.authenticate("admin", cfg.adminPass)) return true;
  web.requestAuthentication();
  return false;
}

static String statusJson() {
  char b[640];
  double mm = measuredMm();
  snprintf(b, sizeof b,
           "{\"version\":\"%s\",\"id\":\"esp32:%s\",\"input\":\"%s\",\"mm\":%.2f,\"trip_mm\":%.2f,"
           "\"edges\":%u,\"encoder_ok\":%s,\"magnet\":\"%s\",\"encoder_errors\":%u,"
           "\"runout\":%s,\"runout_pin\":%d,\"printer\":\"%s:%u\",\"posts_ok\":%u,\"posts_failed\":%u,"
           "\"last_http\":%d,\"last_ok_s_ago\":%ld,\"rssi\":%d,\"ip\":\"%s\",\"uptime_s\":%lu}",
           FW_VERSION, cfg.id, cfg.input == IN_PULSE ? "pulse" : "as5600", mm, mm - tripZero,
           (unsigned)edges, cfg.input == IN_AS5600 && encOk ? "true" : "false",
           cfg.input != IN_AS5600 ? "n/a"
           : !(encStatus & 0x20)  ? "none"
           : (encStatus & 0x10)   ? "too weak"
           : (encStatus & 0x08)   ? "too strong"
                                  : "ok",
           (unsigned)encErrors, runoutSeen ? (runout ? "true" : "false") : "null", cfg.pinRunout, cfg.host,
           cfg.port, (unsigned)post.ok, (unsigned)post.fail, post.lastCode,
           post.lastOkMs ? (long)((millis() - post.lastOkMs) / 1000) : -1L, WiFi.RSSI(),
           WiFi.localIP().toString().c_str(), (unsigned long)(millis() / 1000));
  return String(b);
}

static const char PAGE[] PROGMEM = R"HTML(<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>feedwatch</title>
<style>body{font:15px system-ui,sans-serif;margin:16px;max-width:640px;background:#fff;color:#111}
@media(prefers-color-scheme:dark){body{background:#111;color:#eee}input,select{background:#222;color:#eee}}
td{padding:2px 10px 2px 0}.big{font-size:32px;font-weight:600}button{padding:6px 12px}
fieldset{margin:12px 0}label{display:block;margin:4px 0}input{width:12em}</style></head><body>
<h2>feedwatch</h2><div class="big"><span id="trip">-</span> mm</div>
<p><button onclick="fetch('/zero',{method:'POST'}).then(r=>load())">Zero trip</button>
 (calibration only, the posted counter keeps counting)</p>
<table id="t"></table>
<p><a href="/settings">Settings</a> &middot; <a href="/update">Firmware update</a> &middot; <a href="/status.json">status.json</a></p>
<script>
function load(){fetch('/status.json').then(r=>r.json()).then(s=>{
document.getElementById('trip').textContent=s.trip_mm.toFixed(1);
let h='';for(const k in s)h+='<tr><td>'+k+'</td><td>'+s[k]+'</td></tr>';
document.getElementById('t').innerHTML=h;})}
load();setInterval(load,1000);
</script></body></html>)HTML";

static String esc(const char *s) {
  String o;
  for (; *s; s++) {
    if (*s == '"') o += "&quot;";
    else if (*s == '<') o += "&lt;";
    else if (*s == '&') o += "&amp;";
    else o += *s;
  }
  return o;
}

static String field(const char *name, const char *label, const String &val) {
  return "<label>" + String(label) + "<br><input name=\"" + name + "\" value=\"" + val + "\"></label>";
}

static void pageSettings() {
  if (!authed()) return;
  String h = F("<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" "
               "content=\"width=device-width,initial-scale=1\"><title>feedwatch settings</title>"
               "<style>body{font:15px system-ui,sans-serif;margin:16px;max-width:640px}label{display:block;"
               "margin:6px 0}input,select{width:16em}</style></head><body><h2>feedwatch settings</h2>"
               "<form method=\"post\">");
  h += "<fieldset><legend>Printer</legend>";
  h += field("host", "Printer host or IP", esc(cfg.host));
  h += field("port", "Moonraker port", String(cfg.port));
  h += field("method", "k2core method", esc(cfg.method));
  h += field("apikey", "Moonraker API key (blank if none)", esc(cfg.apikey));
  h += field("id", "Sensor id (posted as esp32:&lt;id&gt;)", esc(cfg.id));
  h += field("interval", "Post every (ms)", String(cfg.intervalMs));
  h += "</fieldset><fieldset><legend>Input</legend><label>Type<br><select name=\"input\">";
  h += String("<option value=\"pulse\"") + (cfg.input == IN_PULSE ? " selected" : "") + ">pulse (BTT SFS v2)</option>";
  h += String("<option value=\"as5600\"") + (cfg.input == IN_AS5600 ? " selected" : "") + ">as5600 (magnetic encoder)</option>";
  h += "</select></label>";
  h += field("p_motion", "Motion pin (pulse)", String(cfg.pinMotion));
  h += field("mm_edge", "mm per edge (pulse)", String(cfg.mmPerEdge, 4));
  h += field("p_sda", "SDA pin (AS5600)", String(cfg.pinSda));
  h += field("p_scl", "SCL pin (AS5600)", String(cfg.pinScl));
  h += field("wheel_mm", "Wheel diameter mm (AS5600)", String(cfg.wheelMm, 3));
  h += field("enc_inv", "Reverse AS5600 direction (0/1)", String(cfg.encInvert ? 1 : 0));
  h += field("scale", "Calibration factor", String(cfg.scale, 5));
  h += field("p_runout", "Runout switch pin (-1 = none)", String(cfg.pinRunout));
  h += field("run_high", "Runout when pin reads HIGH (1) or LOW (0)", String(cfg.runoutHigh ? 1 : 0));
  h += "</fieldset><fieldset><legend>Admin</legend>";
  h += field("admin", "Admin password for this page and OTA (blank = none)", esc(cfg.adminPass));
  h += "</fieldset><button>Save and reboot</button></form><p><a href=\"/\">Back</a></p></body></html>";
  web.send(200, "text/html", h);
}

static void copyArg(const char *name, char *dst, size_t n) {
  if (web.hasArg(name)) strlcpy(dst, web.arg(name).c_str(), n);
}

static void applyField(const char *name, const String &v) {
  // shared by the settings page and the setup portal
  if (!strcmp(name, "input")) cfg.input = (v == "as5600" || v == "1") ? IN_AS5600 : IN_PULSE;
  else if (!strcmp(name, "port")) cfg.port = v.toInt() > 0 ? v.toInt() : 7125;
  else if (!strcmp(name, "interval")) cfg.intervalMs = v.toInt();
  else if (!strcmp(name, "p_motion")) cfg.pinMotion = v.toInt();
  else if (!strcmp(name, "p_runout")) cfg.pinRunout = v.toInt();
  else if (!strcmp(name, "run_high")) cfg.runoutHigh = v.toInt() != 0;
  else if (!strcmp(name, "mm_edge")) cfg.mmPerEdge = v.toFloat();
  else if (!strcmp(name, "p_sda")) cfg.pinSda = v.toInt();
  else if (!strcmp(name, "p_scl")) cfg.pinScl = v.toInt();
  else if (!strcmp(name, "wheel_mm")) cfg.wheelMm = v.toFloat();
  else if (!strcmp(name, "enc_inv")) cfg.encInvert = v.toInt() != 0;
  else if (!strcmp(name, "scale")) cfg.scale = v.toFloat();
}

static const char *NUM_FIELDS[] = {"input", "port", "interval", "p_motion", "p_runout", "run_high", "mm_edge",
                                   "p_sda", "p_scl", "wheel_mm", "enc_inv", "scale"};

static void saveSettings() {
  if (!authed()) return;
  copyArg("host", cfg.host, sizeof cfg.host);
  copyArg("method", cfg.method, sizeof cfg.method);
  copyArg("apikey", cfg.apikey, sizeof cfg.apikey);
  copyArg("id", cfg.id, sizeof cfg.id);
  copyArg("admin", cfg.adminPass, sizeof cfg.adminPass);
  for (const char *f : NUM_FIELDS)
    if (web.hasArg(f)) applyField(f, web.arg(f));
  sanitizeId(cfg.id);
  saveCfg();
  web.send(200, "text/html", "<meta http-equiv=\"refresh\" content=\"8;url=/\">Saved, rebooting...");
  delay(500);
  ESP.restart();
}

static void setupWeb() {
  web.on("/", HTTP_GET, [] { web.send_P(200, "text/html", PAGE); });
  web.on("/status.json", HTTP_GET, [] { web.send(200, "application/json", statusJson()); });
  web.on("/zero", HTTP_POST, [] {
    tripZero = measuredMm();
    web.send(200, "application/json", "{\"ok\":true}");
  });
  web.on("/settings", HTTP_GET, pageSettings);
  web.on("/settings", HTTP_POST, saveSettings);
  web.on("/update", HTTP_GET, [] {
    if (!authed()) return;
    web.send(200, "text/html",
             "<!doctype html><meta name=\"viewport\" content=\"width=device-width\"><h3>feedwatch " FW_VERSION
             "</h3><form method=\"post\" enctype=\"multipart/form-data\"><input type=\"file\" name=\"fw\" "
             "accept=\".bin\"> <button>Update</button></form><p>Use firmware.bin for this board.</p>");
  });
  web.on(
      "/update", HTTP_POST,
      [] {
        if (!authed()) return;
        bool ok = !Update.hasError();
        web.send(ok ? 200 : 500, "text/plain", ok ? "Updated, rebooting." : "Update failed.");
        delay(500);
        if (ok) ESP.restart();
      },
      [] {
        if (!authed()) return;
        HTTPUpload &u = web.upload();
        if (u.status == UPLOAD_FILE_START) Update.begin(UPDATE_SIZE_UNKNOWN);
        else if (u.status == UPLOAD_FILE_WRITE) Update.write(u.buf, u.currentSize);
        else if (u.status == UPLOAD_FILE_END) Update.end(true);
        else if (u.status == UPLOAD_FILE_ABORTED) Update.abort();
      });
  web.onNotFound([] { web.send(404, "text/plain", "not found"); });
  web.begin();
}

// ---- Wi-Fi setup portal

static void runPortal(bool onDemand) {
  WiFiManager wm;
  char port[8], interval[8], input[8], pm[6], pr[6], rh[4], mme[12], sda[6], scl[6], wd[12], inv[4], sc[12];
  snprintf(port, sizeof port, "%u", cfg.port);
  snprintf(interval, sizeof interval, "%u", cfg.intervalMs);
  snprintf(input, sizeof input, "%s", cfg.input == IN_AS5600 ? "as5600" : "pulse");
  snprintf(pm, sizeof pm, "%d", cfg.pinMotion);
  snprintf(pr, sizeof pr, "%d", cfg.pinRunout);
  snprintf(rh, sizeof rh, "%d", cfg.runoutHigh ? 1 : 0);
  snprintf(mme, sizeof mme, "%.4f", cfg.mmPerEdge);
  snprintf(sda, sizeof sda, "%d", cfg.pinSda);
  snprintf(scl, sizeof scl, "%d", cfg.pinScl);
  snprintf(wd, sizeof wd, "%.3f", cfg.wheelMm);
  snprintf(inv, sizeof inv, "%d", cfg.encInvert ? 1 : 0);
  snprintf(sc, sizeof sc, "%.5f", cfg.scale);

  WiFiManagerParameter pHost("host", "Printer host or IP", cfg.host, 63);
  WiFiManagerParameter pPort("port", "Moonraker port", port, 6);
  WiFiManagerParameter pId("id", "Sensor id", cfg.id, 23);
  WiFiManagerParameter pKey("apikey", "Moonraker API key (blank if none)", cfg.apikey, 63);
  WiFiManagerParameter pInput("input", "Input: pulse or as5600", input, 7);
  WiFiManagerParameter pMotion("p_motion", "Motion pin (pulse)", pm, 4);
  WiFiManagerParameter pMme("mm_edge", "mm per edge (pulse)", mme, 11);
  WiFiManagerParameter pSda("p_sda", "SDA pin (AS5600)", sda, 4);
  WiFiManagerParameter pScl("p_scl", "SCL pin (AS5600)", scl, 4);
  WiFiManagerParameter pWd("wheel_mm", "Wheel diameter mm (AS5600)", wd, 11);
  WiFiManagerParameter pInv("enc_inv", "Reverse AS5600 (0/1)", inv, 2);
  WiFiManagerParameter pSc("scale", "Calibration factor", sc, 11);
  WiFiManagerParameter pRun("p_runout", "Runout pin (-1 none)", pr, 4);
  WiFiManagerParameter pRh("run_high", "Runout when HIGH (1) or LOW (0)", rh, 2);
  WiFiManagerParameter pIv("interval", "Post every ms", interval, 6);
  WiFiManagerParameter pAdm("admin", "Admin password (blank none)", cfg.adminPass, 31);
  WiFiManagerParameter *all[] = {&pHost, &pPort, &pId, &pKey, &pInput, &pMotion, &pMme, &pSda,
                                 &pScl,  &pWd,   &pInv, &pSc, &pRun,  &pRh,     &pIv,  &pAdm};
  for (auto *p : all) wm.addParameter(p);

  bool saved = false;
  wm.setSaveParamsCallback([&] { saved = true; });
  wm.setConfigPortalTimeout(300);
  wm.setConnectTimeout(20);
  wm.setTitle("feedwatch");

  char ap[32];
  snprintf(ap, sizeof ap, "feedwatch-%s", cfg.id);
  Serial.printf("setup portal: join Wi-Fi \"%s\" (password feedwatch), open http://192.168.4.1\n", ap);
  bool ok = onDemand ? wm.startConfigPortal(ap, "feedwatch") : wm.autoConnect(ap, "feedwatch");

  if (saved) {
    strlcpy(cfg.host, pHost.getValue(), sizeof cfg.host);
    strlcpy(cfg.id, pId.getValue(), sizeof cfg.id);
    strlcpy(cfg.apikey, pKey.getValue(), sizeof cfg.apikey);
    strlcpy(cfg.adminPass, pAdm.getValue(), sizeof cfg.adminPass);
    for (auto *p : all) applyField(p->getID(), String(p->getValue()));
    sanitizeId(cfg.id);
    saveCfg();
    Serial.println("settings saved, rebooting");
    delay(300);
    ESP.restart();
  }
  if (!ok) Serial.println("no Wi-Fi yet; counting anyway and retrying in the background");
}

// ---- main

static uint32_t buttonDownMs = 0;

void setup() {
  Serial.begin(115200);
  delay(200);
  loadCfg();
  Serial.printf("\nfeedwatch %s, id %s, input %s\n", FW_VERSION, cfg.id, cfg.input == IN_PULSE ? "pulse" : "as5600");
  pinMode(FW_PIN_BUTTON, INPUT_PULLUP);
  startSensing();

  WiFi.mode(WIFI_STA);
  WiFi.setAutoReconnect(true);
  // hold the BOOT button through power-up to reopen the portal; first boot opens it anyway
  bool forced = digitalRead(FW_PIN_BUTTON) == LOW;
  if (forced) {
    delay(1500);
    forced = digitalRead(FW_PIN_BUTTON) == LOW;
  }
  runPortal(forced);

  snprintf(mdnsName, sizeof mdnsName, "feedwatch-%s", cfg.id);
  for (char *p = mdnsName; *p; p++) *p = (*p == '_') ? '-' : tolower((unsigned char)*p);
  ArduinoOTA.setHostname(mdnsName);  // also starts mDNS as <name>.local
  if (cfg.adminPass[0]) ArduinoOTA.setPassword(cfg.adminPass);
  ArduinoOTA.begin();
  MDNS.addService("http", "tcp", 80);
  setupWeb();
  configTime(0, 0, "pool.ntp.org", "time.google.com");
  Serial.printf("http://%s.local/ (%s), posting to %s:%u every %u ms\n", mdnsName,
                WiFi.localIP().toString().c_str(), cfg.host[0] ? cfg.host : "(no printer set)", cfg.port,
                cfg.intervalMs);
}

void loop() {
  ArduinoOTA.handle();
  web.handleClient();
  pumpPost();

  // hold BOOT for 3 s while running to reopen the setup portal
  if (digitalRead(FW_PIN_BUTTON) == LOW) {
    if (!buttonDownMs) buttonDownMs = millis();
    else if (millis() - buttonDownMs > 3000) {
      buttonDownMs = 0;
      runPortal(true);
    }
  } else {
    buttonDownMs = 0;
  }
  delay(5);
}
