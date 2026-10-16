#!/bin/sh
# openk2 tests, run on the Mac (or any Linux box). No printer needed.
#   sh os/system/tests/run.sh            run everything under sh and dash (if present)
#   SHELLS=dash sh os/system/tests/run.sh
# 1. sh -n / dash -n / bash -n on every script.
# 2. shellcheck (from PATH or ~/.local/opt/shellcheck) if available.
# 3. openk2 against a fake printer tree (tests/mkroot.sh) with a fake Moonraker and stubs for
#    init scripts, kill, uci, ip, iptables: dry runs change nothing, print guard refuses,
#    install/switch/revert/uninstall are idempotent, and revert brings the tree back exactly.
# Sample dry-run output is written to tests/sample-*.txt.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
SYS=$(cd "$HERE/.." && pwd)
TMPBASE=$(mktemp -d "${TMPDIR:-/tmp}/openk2-test.XXXXXX")
PASS=0
FAIL=0
MR_PID=""

cleanup() {
    if [ -n "$MR_PID" ]; then
        kill "$MR_PID" 2>/dev/null
        wait "$MR_PID" 2>/dev/null
    fi
    rm -rf "$TMPBASE"
}
trap cleanup EXIT

ok() { PASS=$((PASS + 1)); echo "  ok   $*"; }
bad() { FAIL=$((FAIL + 1)); echo "  FAIL $*"; }
check() { d=$1; shift; if "$@"; then ok "$d"; else bad "$d"; fi; }

echo "== syntax"
for f in "$SYS/openk2" "$SYS/openk2.init" "$SYS/61-openk2-camera" "$HERE/run.sh" "$HERE/mkroot.sh" "$HERE"/stubs/*; do
    check "sh -n ${f#"$SYS"/}" sh -n "$f"
    command -v dash >/dev/null 2>&1 && check "dash -n ${f#"$SYS"/}" dash -n "$f"
done
check "bash -n deploy.sh" bash -n "$SYS/deploy.sh"

echo "== shellcheck"
SC=$(command -v shellcheck 2>/dev/null || true)
[ -z "$SC" ] && [ -x "$HOME/.local/opt/shellcheck/shellcheck" ] && SC="$HOME/.local/opt/shellcheck/shellcheck"
if [ -n "$SC" ]; then
    # busybox dialect: POSIX sh plus `local` and the other ash extensions.
    # SC1090/SC1091: config files sourced at run time. SC2034: rc.common reads START/STOP/USE_PROCD.
    for f in "$SYS/openk2" "$SYS/openk2.init" "$SYS/61-openk2-camera" "$HERE/run.sh" "$HERE/mkroot.sh" "$HERE"/stubs/*; do
        check "shellcheck ${f#"$SYS"/}" "$SC" -s busybox -e SC1090,SC1091,SC2034 "$f"
    done
    check "shellcheck deploy.sh" "$SC" -s bash -e SC1090,SC1091 "$SYS/deploy.sh"
else
    echo "  skip shellcheck not found"
fi

# ---------------------------------------------------------------- fake Moonraker
STATEF="$TMPBASE/print_state"
echo standby > "$STATEF"
printf 'print_stats\nvirtual_sdcard\ngcode_macro START_PRINT\n' > "$TMPBASE/objects"
printf 'HELP\nG28\nSDCARD_PRINT_FILE\nSTART_PRINT\nFIRMWARE_RESTART\n' > "$TMPBASE/help"
python3 "$HERE/fake_moonraker.py" "$STATEF" "$TMPBASE/port" &
MR_PID=$!
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$TMPBASE/port" ] && break; sleep 0.3; done
MR_PORT=$(cat "$TMPBASE/port")

# Every file (with hash and mode), link and dir in the tree except our log, so "nothing changed"
# can be checked. One Python call: forks are slow on some Macs.
snap() { python3 "$HERE/snap.py" "$1" ./mnt/UDISK/openk2/log; }

# The parts revert must restore: everything except our install and the stubs' own logs. .uci is
# compared by value (the stub reorders lines).
snap_system() {
    python3 "$HERE/snap.py" "$1" ./mnt/UDISK/openk2 ./.initlog ./.killlog ./.ucilog ./.netlog \
        ./usr/sbin/openk2 ./etc/init.d/openk2 ./tmp ./.uci
}

has() { grep -q -- "$2" "$1"; }

# same_snap DESC BEFORE AFTER: pass if equal, else fail and show the first differences.
same_snap() {
    if [ "$2" = "$3" ]; then
        ok "$1"
    else
        bad "$1"
        printf '%s\n' "$2" > "$TMPBASE/a.snap"
        printf '%s\n' "$3" > "$TMPBASE/b.snap"
        diff "$TMPBASE/a.snap" "$TMPBASE/b.snap" | sed 's/^/       /' | head -n 20
    fi
}
hasnt() { ! grep -q -- "$2" "$1"; }

run_suite() {
    SH=$1
    echo "== openk2 under $SH"
    R="$TMPBASE/root-$SH"
    B="$TMPBASE/bundle-$SH"
    O="$TMPBASE/out-$SH"
    mkdir -p "$O"
    bash "$SYS/deploy.sh" --bundle-only "$B" > /dev/null
    printf '#!/bin/sh\nexec sleep 3600\n' > "$B/bin/k2core"
    printf '#!/bin/sh\nexec sleep 3600\n' > "$B/bin/k2cam"
    chmod 755 "$B/bin/k2core" "$B/bin/k2cam"
    sh "$HERE/mkroot.sh" "$R"

    export OPENK2_ROOT="$R" OPENK2_PYTHON=python3 OPENK2_MOONRAKER="http://127.0.0.1:$MR_PORT"
    export OPENK2_KILL="$HERE/stubs/fakekill" OPENK2_SETTLE=0
    PATH="$HERE/stubs:$PATH"
    export PATH
    K="$SH $SYS/openk2"
    stub_openk2_init() { cp "$HERE/stubs/initd" "$R/etc/init.d/openk2"; }

    S0=$(snap "$R")
    SYS0=$(snap_system "$R")

    # install
    OPENK2_DRYRUN=1 $K install "$B" > "$O/install-dry.txt" 2>&1
    check "dry-run install exits 0" test $? = 0
    check "dry-run install changes nothing" test "$(snap "$R")" = "$S0"
    check "dry-run install prints the init script copy" has "$O/install-dry.txt" "DRYRUN + install -m 755 .*/etc/init.d/openk2"

    echo printing > "$STATEF"
    $K install "$B" > "$O/install-printing.txt" 2>&1
    check "install refuses while printing (exit 3)" test $? = 3
    check "install while printing changes nothing" test "$(snap "$R")" = "$S0"
    echo standby > "$STATEF"

    $K install "$B" > "$O/install.txt" 2>&1
    check "install exits 0" test $? = 0
    check "install put openk2 in place" test -x "$R/mnt/UDISK/openk2/bin/openk2"
    check "install added the init script" test -x "$R/etc/init.d/openk2"
    check "install linked /usr/sbin/openk2" test "$(readlink "$R/usr/sbin/openk2")" = /mnt/UDISK/openk2/bin/openk2
    check "install wrote config" test -f "$R/mnt/UDISK/openk2/etc/openk2.conf"
    check "install mode is stock" test "$(cat "$R/mnt/UDISK/openk2/state/mode")" = stock
    check "install did not stop anything" test ! -e "$R/.killlog"
    $K install "$B" > "$O/install2.txt" 2>&1
    check "second install exits 0" test $? = 0
    check "second install is a no-op" hasnt "$O/install2.txt" "+ installed"
    stub_openk2_init
    $K klipper-enable all > "$O/klipper-enable-stock.txt" 2>&1
    check "klipper-enable refused before switch" has "$O/klipper-enable-stock.txt" "mode is stock"

    S1=$(snap "$R")

    # switch: guard
    for st in printing paused; do
        echo "$st" > "$STATEF"
        $K switch > "$O/switch-$st.txt" 2>&1
        check "switch refuses while $st (exit 3)" test $? = 3
        check "switch while $st changes nothing" test "$(snap "$R")" = "$S1"
    done
    echo DOWN > "$STATEF"
    $K switch > "$O/switch-down.txt" 2>&1
    check "switch refuses when Moonraker does not answer" test $? = 3
    check "switch with Moonraker down changes nothing" test "$(snap "$R")" = "$S1"
    OPENK2_DRYRUN=1 OPENK2_ASSUME_IDLE=1 $K switch > "$O/switch-down-assume.txt" 2>&1
    check "OPENK2_ASSUME_IDLE=1 goes on when Moonraker is down" test $? = 0
    echo standby > "$STATEF"

    # switch: dry run
    OPENK2_DRYRUN=1 $K switch > "$O/switch-dry.txt" 2>&1
    check "dry-run switch exits 0" test $? = 0
    check "dry-run switch changes nothing" test "$(snap "$R")" = "$S1"
    for want in "DRYRUN + /etc/init.d/app disable" "DRYRUN + /etc/init.d/app stop" \
        "stopping /usr/bin/Monitor (pid 4000001)" "-KILL 4000001" "DRYRUN + /etc/init.d/adbd disable" \
        "DRYRUN + write /etc/hosts" "0.0.0.0 mqtt.crealitycloud.com" "DRYRUN + ip route add unreachable 172.23.88.101/32" \
        "DRYRUN + iptables -A OPENK2_NOCLOUD -p tcp --dport 1883 -j REJECT" \
        "DRYRUN + uci add_list system.ntp.server=0.pool.ntp.org" "DRYRUN + /etc/init.d/openk2 start" \
        "stopping /usr/bin/cam_app"; do
        check "dry-run switch prints: $want" has "$O/switch-dry.txt" "$want"
    done
    check "dry-run switch never touches klipper/moonraker/k2ctl" hasnt "$O/switch-dry.txt" "DRYRUN + .*\(init.d/klipper\|init.d/moonraker\|init.d/k2ctl\|400010[012]\)"
    check "dry-run switch stops Monitor before the daemons it restarts" test "$(grep -m 1 -o 'stopping /usr/bin/[a-zA-Z_-]*' "$O/switch-dry.txt")" = "stopping /usr/bin/Monitor"
    check "dry-run switch never matches the editor (pid 4000300)" hasnt "$O/switch-dry.txt" "4000300"
    check "dry-run switch leaves mdns alone by default" hasnt "$O/switch-dry.txt" "init.d/mdns"

    # switch for real
    $K switch > "$O/switch.txt" 2>&1
    check "switch exits 0" test $? = 0
    check "mode is open" test "$(cat "$R/mnt/UDISK/openk2/state/mode")" = open
    for s in app webrtc device_manager refresh_device_status adbd; do
        check "autostart off: $s" test ! -e "$R/etc/rc.d/S99$s"
    done
    for s in mdns klipper moonraker k2ctl sysntpd; do
        check "autostart kept: $s" test -e "$R/etc/rc.d/S99$s"
    done
    check "openk2 autostart on" test -e "$R/etc/rc.d/S99openk2"
    for p in 4000001 4000002 4000003 4000006 4000008 4000009 4000010 4000011 4000012 4000013 4000014; do
        check "stock pid $p stopped" test ! -d "$R/proc/$p"
    done
    for p in 4000015 4000100 4000101 4000102 4000103 4000300; do
        check "kept running: pid $p" test -d "$R/proc/$p"
    done
    check "k2core started" test -d "$R/proc/4000200"
    check "adb port 5037 closed" hasnt "$R/proc/net/tcp" ":13AD "
    check "hosts has the cloud block" has "$R/etc/hosts" "0.0.0.0 api.crealitycloud.com"
    check "hosts keeps localhost" has "$R/etc/hosts" "127.0.0.1 localhost"
    check "nsswitch reads files first" has "$R/etc/nsswitch.conf" "^hosts: files dns"
    check "route for 172.23.88.101" has "$R/.routes" "unreachable 172.23.88.101"
    check "iptables chain in OUTPUT" has "$R/.iptables" "OUTPUT -j OPENK2_NOCLOUD"
    check "NTP servers set" test "$(OPENK2_ROOT=$R uci get system.ntp.server)" = "0.pool.ntp.org 1.pool.ntp.org 2.pool.ntp.org"
    check "NTP use_dhcp 0" test "$(OPENK2_ROOT=$R uci get system.ntp.use_dhcp)" = 0
    check "camera override added after the stock hook" has "$R/etc/hotplug.d/usb/61-openk2-camera" "openk2 camera-guard"
    check "stock camera hotplug untouched" test "$(cat "$R/etc/hotplug.d/usb/60-v4l")" = "# stock camera hotplug (test stand-in)"

    # The hotplug path starts cam_app again (camera re-plugged): the guard stops it.
    cp -pR "$R/.proc-template/4000012" "$R/.proc-template/4000013" "$R/proc/"
    OPENK2_CAMGUARD_SECS=1 $K camera-guard > "$O/camguard.txt" 2>&1
    check "camera-guard stops cam_app and webrtc_local" test ! -d "$R/proc/4000012" -a ! -d "$R/proc/4000013"
    check "camera-guard leaves no lock" test ! -d "$R/tmp/openk2-camguard"

    # Optional Klipper includes.
    PCFG="$R/mnt/UDISK/printer_data/config/printer.cfg"
    PCFG0=$(cat "$PCFG")
    $K klipper-check > "$O/klipper-check.txt" 2>&1
    check "klipper-check exits 0" test $? = 0
    check "klipper-check: hook can be enabled (SDCARD_PRINT_FILE native only)" has "$O/klipper-check.txt" "k2core_hook.cfg: free"
    check "klipper-check: M5001 can be enabled" has "$O/klipper-check.txt" "k2cam-m5001.cfg: free"
    check "klipper-check changed nothing" test "$(cat "$PCFG")" = "$PCFG0"
    echo M5001 >> "$TMPBASE/help"
    $K klipper-check > "$O/klipper-check-m5001.txt" 2>&1
    check "klipper-check reports an existing M5001" has "$O/klipper-check-m5001.txt" "k2cam-m5001.cfg: conflict: the running Klipper already has a command M5001"
    $K klipper-enable k2cam-m5001 > "$O/klipper-enable-m5001.txt" 2>&1
    check "klipper-enable refuses when M5001 exists" test $? = 1
    check "refused enable leaves printer.cfg alone" test "$(cat "$PCFG")" = "$PCFG0"
    grep -vx M5001 "$TMPBASE/help" > "$TMPBASE/help.t"; mv "$TMPBASE/help.t" "$TMPBASE/help"
    printf 'gcode_macro SDCARD_PRINT_FILE\n' >> "$TMPBASE/objects"
    $K klipper-check > "$O/klipper-check-hook.txt" 2>&1
    check "klipper-check reports an existing SDCARD_PRINT_FILE macro" has "$O/klipper-check-hook.txt" "k2core_hook.cfg: conflict: the running Klipper already has a macro SDCARD_PRINT_FILE"
    grep -vx 'gcode_macro SDCARD_PRINT_FILE' "$TMPBASE/objects" > "$TMPBASE/objects.t"; mv "$TMPBASE/objects.t" "$TMPBASE/objects"
    printf '[gcode_macro K2CAM_TIMELAPSE_FRAME]\ngcode:\n' > "$R/mnt/UDISK/printer_data/config/mine.cfg"
    $K klipper-check > "$O/klipper-check-file.txt" 2>&1
    check "klipper-check reports a definition in the config folder" has "$O/klipper-check-file.txt" "k2cam.cfg: conflict: K2CAM_TIMELAPSE_FRAME is already defined in mine.cfg"
    rm -f "$R/mnt/UDISK/printer_data/config/mine.cfg"
    echo printing > "$STATEF"
    $K klipper-enable all > /dev/null 2>&1
    check "klipper-enable refuses while printing (exit 3)" test $? = 3
    echo standby > "$STATEF"
    OPENK2_DRYRUN=1 $K klipper-enable all > "$O/klipper-enable-dry.txt" 2>&1
    check "dry-run klipper-enable changes nothing" test "$(cat "$PCFG")" = "$PCFG0"
    $K klipper-enable all > "$O/klipper-enable.txt" 2>&1
    check "klipper-enable all exits 0" test $? = 0
    check "all leaves out k2cam-m5001" hasnt "$PCFG" "include k2cam-m5001"
    # Stock Creality modules loaded: M5001 is theirs, never include the k2cam one.
    printf 'box\nmotor_control\n' >> "$TMPBASE/objects"
    $K klipper-check > "$O/klipper-check-stock.txt" 2>&1
    check "klipper-check: M5001 refused with the stock modules loaded" has "$O/klipper-check-stock.txt" "k2cam-m5001.cfg: conflict: the stock Creality Klipper modules are loaded (box)"
    $K klipper-enable k2cam-m5001 > "$O/klipper-enable-m5001-stock.txt" 2>&1
    check "klipper-enable k2cam-m5001 refused with the stock modules (exit 1)" test $? = 1
    check "M5001 include not added" hasnt "$PCFG" "include k2cam-m5001"
    grep -vx -e box -e motor_control "$TMPBASE/objects" > "$TMPBASE/objects.t"; mv "$TMPBASE/objects.t" "$TMPBASE/objects"
    $K klipper-enable k2cam-m5001 > /dev/null 2>&1
    check "k2cam-m5001 enabled by name on a Klipper without the stock modules" has "$PCFG" "^\[include k2cam-m5001.cfg\]"
    check "includes go before SAVE_CONFIG" test "$(awk '/^\[include k2c/{i=NR} /SAVE_CONFIG -/{s=NR} END{print (i<s)}' "$PCFG")" = 1
    check "SAVE_CONFIG block still last" test "$(tail -n 1 "$PCFG")" = "#*# version = 1"
    for n in k2core_hook k2cam k2cam-m5001; do
        check "included: $n" has "$PCFG" "^\[include $n.cfg\]\$"
        check "copied: $n.cfg" test -f "$R/mnt/UDISK/printer_data/config/$n.cfg"
    done
    check "printer.cfg backed up" test -f "$R/mnt/UDISK/openk2/state/orig/printer.cfg.before-openk2"
    check "enable says next power cycle" has "$O/klipper-enable.txt" "next power cycle"
    P1=$(cat "$PCFG")
    $K klipper-enable all > /dev/null 2>&1
    check "second klipper-enable is a no-op" test "$(cat "$PCFG")" = "$P1"
    check "Klipper never restarted (no klipper init call)" hasnt "$R/.initlog" "^klipper "
    $K klipper-disable k2cam > /dev/null 2>&1
    check "klipper-disable k2cam removes only that include" test "$(grep -c '^\[include k2c' "$PCFG")" = 2
    $K klipper-enable k2cam > /dev/null 2>&1
    check "udhcpc started for wlan0" has "$R/.netlog" "udhcpc -b -i wlan0"
    check "wpa_supplicant left alone (already running)" hasnt "$R/.netlog" "wpa_supplicant"

    S2SYS=$(snap_system "$R" | grep -v ' ./\.iptables ')
    IPT2=$(sort "$R/.iptables")
    $K switch > "$O/switch2.txt" 2>&1
    check "second switch exits 0" test $? = 0
    check "second switch: hosts block once" test "$(grep -c '^0.0.0.0 api.crealitycloud.com$' "$R/etc/hosts")" = 1
    check "second switch: one route per address" test "$(grep -c 'unreachable 172.23.88.101' "$R/.routes")" = 1
    check "second switch: one OUTPUT jump" test "$(grep -c 'OUTPUT -j OPENK2_NOCLOUD' "$R/.iptables")" = 1
    same_snap "second switch leaves the system as the first did" "$S2SYS" "$(snap_system "$R" | grep -v ' ./\.iptables ')"
    # The iptables stub appends refilled rules after the OUTPUT jump; compare the rule set.
    same_snap "second switch: same iptables rules" "$IPT2" "$(sort "$R/.iptables")"

    # boot (what /etc/init.d/openk2 runs): routes come back after a reboot
    : > "$R/.routes"
    $K boot > "$O/boot.txt" 2>&1
    check "boot exits 0" test $? = 0
    check "boot puts the routes back" has "$R/.routes" "unreachable 172.23.88.101"
    check "boot ends the boot animation" test -e "$R/tmp/load_done"

    $K status > "$O/status-open.txt" 2>&1
    check "status exits 0" test $? = 0
    check "status shows mode open" has "$O/status-open.txt" "mode: *open"
    check "status prints the stock-running line once" test "$(grep -c 'stock running' "$O/status-open.txt")" = 1 -a "$(grep -c '^/usr/bin/' "$O/status-open.txt")" = 0

    # revert
    echo paused > "$STATEF"
    S3=$(snap "$R")
    $K revert > "$O/revert-paused.txt" 2>&1
    check "revert refuses while paused (exit 3)" test $? = 3
    check "revert while paused changes nothing" test "$(snap "$R")" = "$S3"
    echo complete > "$STATEF"

    OPENK2_DRYRUN=1 $K revert > "$O/revert-dry.txt" 2>&1
    check "dry-run revert exits 0" test $? = 0
    check "dry-run revert changes nothing" test "$(snap "$R")" = "$S3"
    for want in "DRYRUN + /etc/init.d/openk2 disable" "DRYRUN + iptables -X OPENK2_NOCLOUD" \
        "DRYRUN + ip route del unreachable 172.23.88.101/32" "DRYRUN + rm -f /etc/nsswitch.conf" \
        "DRYRUN + uci add_list system.ntp.server=ntp5.aliyun.com" "DRYRUN + /etc/init.d/app enable" \
        "DRYRUN + /etc/init.d/app start" "DRYRUN + env ACTION=add MDEV=main-video0 /usr/bin/auto_uvc.sh" \
        "DRYRUN + rm -f /etc/hotplug.d/usb/61-openk2-camera" "DRYRUN + write /mnt/UDISK/printer_data/config/printer.cfg"; do
        check "dry-run revert prints: $want" has "$O/revert-dry.txt" "$want"
    done

    $K revert > "$O/revert.txt" 2>&1
    check "revert exits 0" test $? = 0
    check "mode is stock" test "$(cat "$R/mnt/UDISK/openk2/state/mode")" = stock
    if [ "$(snap_system "$R")" = "$SYS0" ]; then
        ok "revert restored the system exactly (files, rc.d, processes, routes, iptables)"
    else
        bad "revert restored the system exactly"
        snap_system "$R" > "$O/after.snap"; echo "$SYS0" > "$O/before.snap"
        diff "$O/before.snap" "$O/after.snap" | sed 's/^/       /' | head -n 20
    fi
    check "revert restored NTP" test "$(OPENK2_ROOT=$R uci get system.ntp.server)" = "ntp5.aliyun.com 0.openwrt.pool.ntp.org 0.cn.pool.ntp.org"
    check "revert restored NTP use_dhcp (unset)" test -z "$(OPENK2_ROOT=$R uci -q get system.ntp.use_dhcp)"
    check "openk2 autostart off" test ! -e "$R/etc/rc.d/S99openk2"
    check "k2core stopped" test ! -d "$R/proc/4000200"
    check "revert: cam_app running" test -d "$R/proc/4000012"
    check "revert: /tmp/.cam_version has manufactory" has "$R/tmp/.cam_version" manufactory
    check "revert: no libnss warning (libnss_files.so.2 present)" hasnt "$O/switch.txt" "libnss_files not found"
    check "revert put printer.cfg back exactly" test "$(cat "$PCFG")" = "$PCFG0"
    check "revert removed the include copies" test ! -e "$R/mnt/UDISK/printer_data/config/k2core_hook.cfg"

    # The stubs' own call logs grow on every run; everything else must stay the same.
    S4=$(snap "$R" | grep -v -e ' ./\.initlog ' -e ' ./\.killlog ')
    $K revert > "$O/revert2.txt" 2>&1
    check "second revert exits 0" test $? = 0
    same_snap "second revert changes nothing but the log" "$S4" "$(snap "$R" | grep -v -e ' ./\.initlog ' -e ' ./\.killlog ')"

    $K status > "$O/status-stock.txt" 2>&1
    check "status shows mode stock" has "$O/status-stock.txt" "mode: *stock"

    # uninstall from open mode reverts first
    $K switch > /dev/null 2>&1
    $K uninstall > "$O/uninstall.txt" 2>&1
    check "uninstall exits 0" test $? = 0
    check "uninstall reverted first" has "$O/uninstall.txt" "reverting first"
    check "uninstall removed the init script" test ! -e "$R/etc/init.d/openk2"
    check "uninstall removed the link" test ! -e "$R/usr/sbin/openk2" -a ! -L "$R/usr/sbin/openk2"
    check "uninstall removed bin, etc, state" test ! -e "$R/mnt/UDISK/openk2/bin" -a ! -e "$R/mnt/UDISK/openk2/state"
    check "uninstall kept the log" test -s "$R/mnt/UDISK/openk2/log/openk2.log"
    check "system back to stock after uninstall" test "$(snap_system "$R")" = "$SYS0"
    $K uninstall > "$O/uninstall2.txt" 2>&1
    check "second uninstall exits 0" test $? = 0

    # An existing nsswitch.conf that reads DNS first is backed up and restored.
    R2="$TMPBASE/root2-$SH"
    sh "$HERE/mkroot.sh" "$R2" "hosts: dns files"
    OPENK2_ROOT="$R2" $K install "$B" > /dev/null 2>&1
    cp "$HERE/stubs/initd" "$R2/etc/init.d/openk2"
    N0=$(cat "$R2/etc/nsswitch.conf")
    OPENK2_ROOT="$R2" $K switch > "$O/switch-ns.txt" 2>&1
    check "nsswitch: switch exits 0" test $? = 0
    check "nsswitch: hosts line now files first" has "$R2/etc/nsswitch.conf" "^hosts: files dns"
    check "nsswitch: other lines kept" has "$R2/etc/nsswitch.conf" "^passwd: files"
    OPENK2_ROOT="$R2" $K revert > /dev/null 2>&1
    check "nsswitch: revert restored the original" test "$(cat "$R2/etc/nsswitch.conf")" = "$N0"

    # Without k2cam the stock camera keeps running; without k2core switch refuses.
    R3="$TMPBASE/root3-$SH"
    sh "$HERE/mkroot.sh" "$R3"
    rm -f "$B/bin/k2cam"
    OPENK2_ROOT="$R3" $K install "$B" > /dev/null 2>&1
    cp "$HERE/stubs/initd" "$R3/etc/init.d/openk2"
    OPENK2_ROOT="$R3" $K switch > "$O/switch-nocam.txt" 2>&1
    check "no k2cam: switch exits 0" test $? = 0
    check "no k2cam: cam_app kept" test -d "$R3/proc/4000012"
    check "no k2cam: no camera override" test ! -e "$R3/etc/hotplug.d/usb/61-openk2-camera"
    OPENK2_ROOT="$R3" $K revert > /dev/null 2>&1

    # Camera busy when the stock camera starts: three tries, then a clear error and exit 1.
    cp "$B/bin/k2core" "$B/bin/k2cam"
    OPENK2_ROOT="$R3" $K install "$B" > /dev/null 2>&1
    cp "$HERE/stubs/initd" "$R3/etc/init.d/openk2"
    OPENK2_ROOT="$R3" $K switch > /dev/null 2>&1
    touch "$R3/.cam_busy"
    OPENK2_ROOT="$R3" $K revert > "$O/revert-cambusy.txt" 2>&1
    check "camera busy: revert exits 1" test $? = 1
    check "camera busy: three tries" has "$O/revert-cambusy.txt" "try 3 of 3"
    check "camera busy: clear error" has "$O/revert-cambusy.txt" "ERROR: the stock camera did not start after 3 tries"
    check "camera busy: the rest is back to stock" test "$(cat "$R3/mnt/UDISK/openk2/state/mode")" = stock
    rm -f "$R3/.cam_busy"
    OPENK2_ROOT="$R3" $K revert > "$O/revert-camretry.txt" 2>&1
    check "camera free again: revert starts it" test $? = 0 -a -d "$R3/proc/4000012"
    rm -f "$R3/mnt/UDISK/openk2/bin/k2core" "$B/bin/k2cam"
    S5=$(snap "$R3")
    OPENK2_ROOT="$R3" $K switch > "$O/switch-nocore.txt" 2>&1
    check "no k2core: switch refuses" test $? = 2
    check "no k2core: nothing changed" test "$(snap "$R3")" = "$S5"

    # Keep the sample dry-run output (from the first shell only), with the kill stub shown as the
    # plain kill the printer uses.
    if [ "$SH" = sh ]; then
        for f in "$O"/*.txt; do
            sed "s#$HERE/stubs/fakekill#kill#g" "$f" > "$f.t" && mv "$f.t" "$f"
        done
        cp "$O/switch-dry.txt" "$HERE/sample-dryrun-switch.txt"
        cp "$O/revert-dry.txt" "$HERE/sample-dryrun-revert.txt"
        cp "$O/install-dry.txt" "$HERE/sample-dryrun-install.txt"
        cp "$O/switch-printing.txt" "$HERE/sample-refuse-printing.txt"
        cp "$O/status-open.txt" "$HERE/sample-status-open.txt"
        cp "$O/klipper-check-stock.txt" "$HERE/sample-klipper-check-stock-modules.txt"
    fi
    unset OPENK2_ROOT
}

for s in ${SHELLS:-sh dash}; do
    command -v "$s" >/dev/null 2>&1 || { echo "== $s not installed, skipped"; continue; }
    run_suite "$s"
done

echo "== $PASS passed, $FAIL failed"
[ "$FAIL" = 0 ]
