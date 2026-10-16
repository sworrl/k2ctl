#!/bin/bash
# Install k2eye on this computer (macOS or Linux) and hook it into Claude Code and
# Antigravity (agy) as an MCP server.
#
#   deploy/k2eye/install.sh [printer-ip]        (default: K2_IP from deploy/local.env)
#
# What it does, in order:
#   1. builds k2eye (needs Go) into ~/.local/bin, unless K2EYE_BIN points at a built one
#   2. checks for ffmpeg (live camera frames need it; without it only the printer AI's
#      own capture is available, and only while a print runs)
#   3. writes ~/.config/k2eye/config.json if there is none (watcher OFF, nothing paid)
#   4. makes one token per agent, view+analyze, each in its own 0600 file
#   5. runs the daemon at login (launchd on macOS, systemd --user on Linux)
#   6. registers the MCP server with `claude` and `agy` if they are installed
# Re-running it is safe: existing config, tokens and registrations are kept.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
[ -f "$ROOT/deploy/local.env" ] && . "$ROOT/deploy/local.env"
IP="${1:-${K2_IP:-}}"
[ -n "$IP" ] || { echo "printer IP needed: pass it, or set K2_IP in deploy/local.env" >&2; exit 2; }
BIN_DIR="$HOME/.local/bin"
CFG_DIR="${K2EYE_DIR:-$HOME/.config/k2eye}"
mkdir -p "$BIN_DIR" "$CFG_DIR"
chmod 700 "$CFG_DIR"

echo "==> k2eye binary"
if [ -n "${K2EYE_BIN:-}" ]; then
  install -m 755 "$K2EYE_BIN" "$BIN_DIR/k2eye"
else
  command -v go >/dev/null || { echo "Go is needed to build k2eye (or set K2EYE_BIN)" >&2; exit 1; }
  LDF="-s -w -X main.version=$(cd "$ROOT" && git describe --always --dirty 2>/dev/null || echo dev)"
  if [ "$(uname -s)" = Darwin ]; then
    # macOS Local Network privacy identifies a program by its Mach-O LC_UUID, and Go's own
    # linker writes none: without it the background daemon gets "no route to host" to the
    # printer even after you allow it. The system linker (clang) adds one.
    (cd "$ROOT" && CGO_ENABLED=1 go build -trimpath -ldflags "$LDF -linkmode=external" -o "$BIN_DIR/k2eye" ./cmd/k2eye)
  else
    (cd "$ROOT" && go build -trimpath -ldflags "$LDF" -o "$BIN_DIR/k2eye" ./cmd/k2eye)
  fi
fi
if [ "$(uname -s)" = Darwin ]; then
  # a stable identity, so the Local Network permission sticks across rebuilds
  codesign -s - -i com.falcontechnix.k2eye -f "$BIN_DIR/k2eye"
  echo "macOS: the first time the daemon reaches the printer, allow k2eye under"
  echo "System Settings > Privacy & Security > Local Network."
fi
K2EYE="$BIN_DIR/k2eye"

echo "==> ffmpeg"
if command -v ffmpeg >/dev/null || [ -x "$BIN_DIR/ffmpeg" ]; then
  echo "found: $(command -v ffmpeg || echo "$BIN_DIR/ffmpeg")"
else
  echo "NOT FOUND. Live frames are off until ffmpeg is installed (brew install ffmpeg,"
  echo "apt install ffmpeg, or a static build in $BIN_DIR). Printer captures still work."
fi

echo "==> config"
if [ -f "$CFG_DIR/config.json" ]; then
  echo "keeping $CFG_DIR/config.json"
else
  K2EYE_DIR="$CFG_DIR" "$K2EYE" init -printer "$IP"
  if [ -x "$BIN_DIR/ffmpeg" ] && ! command -v ffmpeg >/dev/null; then
    # launchd/systemd get a short PATH; point the config at the binary directly
    /usr/bin/python3 - "$CFG_DIR/config.json" "$BIN_DIR/ffmpeg" <<'PY'
import json, sys
p, ff = sys.argv[1], sys.argv[2]
c = json.load(open(p)); c["ffmpeg"] = ff
json.dump(c, open(p, "w"), indent=2)
PY
  fi
fi

echo "==> tokens"
mktoken() { # name file
  if [ -s "$2" ]; then echo "keeping $2"; return; fi
  K2EYE_DIR="$CFG_DIR" "$K2EYE" token add "$1" view,analyze 2>/dev/null > "$2.tmp"
  chmod 600 "$2.tmp"; mv "$2.tmp" "$2"
  echo "made token $1 -> $2"
}
mktoken claude-code "$CFG_DIR/claude.token"
mktoken antigravity "$CFG_DIR/agy.token"

echo "==> daemon"
AGENT_PATH="$BIN_DIR:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"
case "$(uname -s)" in
Darwin)
  PL="$HOME/Library/LaunchAgents/com.falcontechnix.k2eye.plist"
  mkdir -p "$(dirname "$PL")" "$HOME/Library/Logs"
  sed -e "s|@K2EYE@|$K2EYE|g" -e "s|@PATH@|$AGENT_PATH|g" -e "s|@HOME@|$HOME|g" -e "s|@CFG@|$CFG_DIR|g" \
    "$HERE/com.falcontechnix.k2eye.plist" > "$PL"
  launchctl bootout "gui/$(id -u)" "$PL" 2>/dev/null || true
  launchctl bootstrap "gui/$(id -u)" "$PL"
  echo "launchd agent loaded ($PL), log: ~/Library/Logs/k2eye.log"
  ;;
Linux)
  UNIT="$HOME/.config/systemd/user/k2eye.service"
  mkdir -p "$(dirname "$UNIT")"
  sed -e "s|@K2EYE@|$K2EYE|g" -e "s|@PATH@|$AGENT_PATH|g" -e "s|@CFG@|$CFG_DIR|g" "$HERE/k2eye.service" > "$UNIT"
  systemctl --user daemon-reload
  systemctl --user enable --now k2eye.service
  echo "systemd user unit running ($UNIT), log: journalctl --user -u k2eye"
  ;;
esac
sleep 2
curl -s -m 3 "http://$(/usr/bin/python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["listen"])' "$CFG_DIR/config.json")/healthz" || echo "daemon did not answer yet; check the log"
echo

echo "==> MCP registrations"
if command -v claude >/dev/null; then
  if claude mcp get k2eye >/dev/null 2>&1; then echo "claude: k2eye already registered"
  else claude mcp add --scope user k2eye -- "$K2EYE" mcp -token-file "$CFG_DIR/claude.token" && echo "claude: registered (user scope)"; fi
fi
if command -v agy >/dev/null; then
  if agy mcp list 2>/dev/null | grep -q '\bk2eye\b'; then echo "agy: k2eye already registered"
  else agy mcp add k2eye "$K2EYE" mcp -token-file "$CFG_DIR/agy.token" && echo "agy: registered"; fi
fi
echo "done. Try: k2eye snap /tmp/k2.jpg   or ask Claude/agy to 'look at the printer camera'."
