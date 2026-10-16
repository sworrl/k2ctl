#!/bin/sh
# Build a fake K2 tree for the openk2 tests: init scripts, rc.d links, /etc/hosts, the camera
# hotplug file, UCI NTP settings, and a fake /proc with the stock daemons, Klipper, Moonraker and
# k2ctl "running". Paths and names come from docs/cleanroom/system-boot.md and network-cloud.md.
#   mkroot.sh DIR [nsswitch-line]
set -e
R=$1
NS=${2:-}
HERE=$(cd "$(dirname "$0")" && pwd)
rm -rf "$R"
mkdir -p "$R/etc/init.d" "$R/etc/rc.d" "$R/etc/hotplug.d/usb" "$R/etc/wifi/wpa_supplicant" \
    "$R/usr/bin" "$R/usr/sbin" "$R/bin" "$R/lib" "$R/tmp" "$R/var/run" "$R/sys/class/net/wlan0" \
    "$R/dev/v4l/by-id" "$R/proc/net" "$R/.proc-template" "$R/mnt/UDISK"

printf 'DISTRIB_ID=OpenWrt\nDISTRIB_RELEASE=21.02-SNAPSHOT\n' > "$R/etc/openwrt_release"
printf '127.0.0.1 localhost\n::1 localhost ip6-localhost ip6-loopback\n' > "$R/etc/hosts"
[ -n "$NS" ] && printf 'passwd: files\n%s\n' "$NS" > "$R/etc/nsswitch.conf"
printf '# stock camera hotplug (test stand-in)\n' > "$R/etc/hotplug.d/usb/60-v4l"
printf 'network={\n}\n' > "$R/etc/wifi/wpa_supplicant/wpa_supplicant.conf"
: > "$R/lib/libnss_files.so.2"
: > "$R/dev/v4l/by-id/main-video0"
echo 4000100 > "$R/var/run/klippy.pid"

# Klipper config folder: printer.cfg with includes and a SAVE_CONFIG block, one macro file.
mkdir -p "$R/mnt/UDISK/printer_data/config"
cat > "$R/mnt/UDISK/printer_data/config/printer.cfg" <<'CFG'
# Version: v1.1.260206
[include printer_params.cfg]
[include gcode_macro.cfg]
[include material_guard.cfg]

[printer]
kinematics: corexy

#*# <---------------------- SAVE_CONFIG ---------------------->
#*# DO NOT EDIT THIS BLOCK OR BELOW. The contents are auto-generated.
#*#
#*# [bed_mesh default]
#*# version = 1
CFG
printf '[gcode_macro START_PRINT]\ngcode:\n  G28\n' > "$R/mnt/UDISK/printer_data/config/gcode_macro.cfg"

for s in app webrtc device_manager refresh_device_status adbd mdns sysntpd klipper moonraker k2ctl \
         dropbear wipe_data; do
    cp "$HERE/stubs/initd" "$R/etc/init.d/$s"
    touch "$R/etc/rc.d/S99$s"
done

cat > "$R/usr/bin/report.sh" <<'EOF'
#!/bin/sh
R=${OPENK2_ROOT:?}
echo "report.sh $*" >> "$R/.initlog"
[ "$1" = stop ] && for p in "$R"/proc/[0-9]*; do [ "$(cat "$p/comm" 2>/dev/null)" = log_main ] && rm -rf "$p"; done
exit 0
EOF
cat > "$R/usr/bin/auto_uvc.sh" <<'EOF'
#!/bin/sh
R=${OPENK2_ROOT:?}
echo "auto_uvc.sh ACTION=$ACTION MDEV=$MDEV" >> "$R/.initlog"
# Camera busy: the version file comes out without manufactory and cam_app exits at once.
if [ -e "$R/.cam_busy" ]; then echo '{"FwVersion":""}' > "$R/tmp/.cam_version"; exit 0; fi
echo '{"manufactory":"test","FwVersion":"1.0"}' > "$R/tmp/.cam_version"
for t in "$R"/.proc-template/*; do
  [ "$(cat "$t/group")" = camera ] && [ ! -d "$R/proc/${t##*/}" ] && cp -pR "$t" "$R/proc/"
done
exit 0
EOF
chmod 755 "$R/usr/bin/report.sh" "$R/usr/bin/auto_uvc.sh"

# mkproc PID GROUP COMM EXE ARGV... (template, and running now unless GROUP is openk2)
mkproc() {
    pid=$1 group=$2 comm=$3 exe=$4
    shift 4
    t="$R/.proc-template/$pid"
    mkdir -p "$t"
    echo "$group" > "$t/group"
    echo "$comm" > "$t/comm"
    ln -s "$exe" "$t/exe"
    for a in "$@"; do printf '%s\0' "$a"; done > "$t/cmdline"
    [ "$group" = openk2 ] || cp -pR "$t" "$R/proc/"
}
mkproc 4000001 app Monitor /usr/bin/Monitor /usr/bin/Monitor
mkproc 4000002 app master-server /usr/bin/master-server /usr/bin/master-server
mkproc 4000003 app wifi-server /usr/bin/wifi-server /usr/bin/wifi-server
mkproc 4000004 app audio-server /usr/bin/audio-server /usr/bin/audio-server
mkproc 4000005 app app-server /usr/bin/app-server /usr/bin/app-server
mkproc 4000006 app display-server /usr/bin/display-server /usr/bin/display-server
mkproc 4000007 app upgrade-server /usr/bin/upgrade-server /usr/bin/upgrade-server
mkproc 4000008 app web-server /usr/bin/web-server /usr/bin/web-server
mkproc 4000009 webrtc webrtc /usr/bin/webrtc /usr/bin/webrtc '<device-id>' 2
mkproc 4000010 app log_main /usr/bin/log_main /usr/bin/log_main
mkproc 4000011 device_manager device_manager /usr/bin/device_manager /usr/bin/device_manager
mkproc 4000012 camera cam_app /usr/bin/cam_app /usr/bin/cam_app -i /dev/v4l/by-id/main-video0 -t 0 -w 1280 -h 720 -f 15 -c
mkproc 4000013 camera webrtc_local /usr/bin/webrtc_local /usr/bin/webrtc_local
mkproc 4000014 adbd adbd /bin/adbd /bin/adbd -D
mkproc 4000015 mdns mdns /usr/bin/mdns /usr/bin/mdns --service '_Creality-<device-id>._udp.local' --port 5353 --hostname K2-TEST
mkproc 4000016 wipe_data wipe_data /usr/bin/wipe_data /usr/bin/wipe_data
mkproc 4000100 klipper python3 /usr/share/klippy-env/bin/python3 /usr/share/klippy-env/bin/python /usr/share/klipper/klippy/klippy.py printer.cfg
mkproc 4000101 moonraker python /usr/share/moonraker-env/bin/python3 /usr/share/moonraker-env/bin/python /usr/share/moonraker/moonraker/moonraker.py -c /usr/share/moonraker/moonraker.conf
mkproc 4000102 k2ctl k2ctl /mnt/UDISK/k2ctl/k2ctl /mnt/UDISK/k2ctl/k2ctl -listen :8085
mkproc 4000103 wifi wpa_supplicant /usr/sbin/wpa_supplicant wpa_supplicant -iwlan0 -Dnl80211 -c /etc/wifi/wpa_supplicant/wpa_supplicant.conf
mkproc 4000200 openk2 k2core /mnt/UDISK/openk2/bin/k2core /mnt/UDISK/openk2/bin/k2core
# An editor with a watched path on its command line must never be matched.
mkproc 4000300 user vi /usr/bin/vi vi /usr/bin/master-server.notes

# adbd listening on 0.0.0.0:5037 (0x13AD), state 0A = LISTEN.
cat > "$R/proc/net/tcp" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   1: 00000000:1BD5 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1002 1 0
   0: 00000000:13AD 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1001 1 0
EOF

# UCI system.ntp as observed (system-boot.md 7.2).
: > "$R/.routes"
: > "$R/.iptables"
printf 'system.ntp=timeserver\nsystem.ntp.enabled=1\nsystem.ntp.server=ntp5.aliyun.com 0.openwrt.pool.ntp.org 0.cn.pool.ntp.org\n' > "$R/.uci"
