use std::collections::HashSet;
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use anyhow::{bail, Context, Result};
use clap::{Parser, Subcommand};
use k2_ota::{
    apply_image, check_for_update, detect_active_slot, load_pending, manual_rollback, now_iso,
    perform_ota_update, verify_boot, BootHealth, BootVerifyOutcome, LiveSystemOps, OtaConfig,
    DEFAULT_OTA_DIR, DEFAULT_STATE_DIR,
};
use serde::{Deserialize, Serialize};
use serde_json::Value;

const CLOUD_HOSTS: &[&str] = &[
    "api.crealitycloud.com",
    "crealitycloud.com",
    "model-admin.crealitycloud.com",
    "file-oss.crealitycloud.com",
    "iot.crealitycloud.com",
    "mqtt.crealitycloud.com",
    "log.crealitycloud.com",
    "upgrade.crealitycloud.com",
    "us-mqtt.crealitycloud.com",
    "eu-mqtt.crealitycloud.com",
    "api.crealitycloud.cn",
    "crealitycloud.cn",
];

const BLOCK_IPS: &[&str] = &["47.254.44.89", "47.88.2.201"];
const HOSTS_BEGIN: &str = "# BEGIN OPENK2 NOCLOUD";
const HOSTS_END: &str = "# END OPENK2 NOCLOUD";
const ALL_STOCK_SERVICES: &[&str] = &[
    "app",
    "webrtc",
    "device_manager",
    "refresh_device_status",
    "adbd",
    "mdns",
];
const STOCK_DAEMONS: &[&str] = &[
    "/usr/bin/Monitor",
    "/usr/bin/master-server",
    "/usr/bin/wifi-server",
    "/usr/bin/audio-server",
    "/usr/bin/app-server",
    "/usr/bin/display-server",
    "/usr/bin/upgrade-server",
    "/usr/bin/web-server",
    "/usr/bin/webrtc",
    "/usr/bin/log_main",
    "/usr/bin/device_manager",
    "/usr/bin/cam_app",
    "/usr/bin/webrtc_local",
];
const OUR_DAEMONS: &[&str] = &["k2core", "k2cam", "k2screen", "k2eye", "k2ctl"];
const KLIPPER_INCLUDES: &[&str] = &["k2core_hook", "k2cam", "k2cam-m5001"];
const STOCK_MODULE_OBJECTS: &[&str] = &[
    "box",
    "motor_control",
    "filament_rack",
    "prtouch_v1",
    "prtouch_v2",
    "prtouch_v3",
    "load_ai",
];

#[derive(Debug, Parser)]
#[command(name = "openk2", version, about = "OpenK2 firmware mode, service, Klipper, and OTA tool")]
struct Cli {
    #[arg(long, default_value = "/")]
    root: PathBuf,
    #[arg(long)]
    dry_run: bool,
    #[arg(long, default_value = "http://127.0.0.1:7125")]
    moonraker: String,
    #[arg(long, default_value = "/mnt/UDISK/openk2")]
    dir: PathBuf,
    #[arg(long, default_value = DEFAULT_STATE_DIR)]
    state_dir: PathBuf,
    #[arg(long, default_value = DEFAULT_OTA_DIR)]
    ota_dir: PathBuf,
    #[arg(long, default_value = "/mnt/UDISK/printer_data/config/printer.cfg")]
    printer_cfg: PathBuf,
    #[command(subcommand)]
    command: Cmd,
}

#[derive(Debug, Subcommand)]
enum Cmd {
    Status,
    Install {
        src: Option<PathBuf>,
    },
    Switch,
    Revert,
    Uninstall,
    Boot,
    Heal {
        #[arg(long)]
        recover_klipper: bool,
    },
    CameraGuard,
    KlipperCheck,
    KlipperEnable {
        names: Vec<String>,
    },
    KlipperDisable {
        names: Vec<String>,
    },
    Ota {
        #[command(subcommand)]
        cmd: OtaCmd,
    },
}

#[derive(Debug, Subcommand)]
enum OtaCmd {
    Status,
    Check {
        #[arg(long)]
        manifest_url: Option<String>,
    },
    Apply {
        #[arg(long)]
        path: Option<PathBuf>,
        #[arg(long)]
        no_reboot: bool,
        #[arg(long)]
        yes: bool,
    },
    Rollback {
        #[arg(long)]
        no_reboot: bool,
        #[arg(long)]
        yes: bool,
    },
    VerifyBoot {
        #[arg(long)]
        no_reboot: bool,
    },
}

struct Ctx {
    root: PathBuf,
    dry_run: bool,
    moonraker: String,
    dir: PathBuf,
    state_dir: PathBuf,
    ota_dir: PathBuf,
    printer_cfg: PathBuf,
}

impl Ctx {
    fn from_cli(cli: &Cli) -> Self {
        Self {
            root: cli.root.clone(),
            dry_run: cli.dry_run,
            moonraker: cli.moonraker.trim_end_matches('/').to_string(),
            dir: cli.dir.clone(),
            state_dir: cli.state_dir.clone(),
            ota_dir: cli.ota_dir.clone(),
            printer_cfg: cli.printer_cfg.clone(),
        }
    }

    fn on_root(&self, abs: &str) -> PathBuf {
        let rel = abs.trim_start_matches('/');
        if rel.is_empty() {
            self.root.clone()
        } else {
            self.root.join(rel)
        }
    }

    fn mode(&self) -> String {
        fs::read_to_string(self.state_dir.join("mode"))
            .map(|s| {
                let t = s.trim();
                if t.is_empty() {
                    "stock".into()
                } else {
                    t.to_string()
                }
            })
            .unwrap_or_else(|_| "stock".into())
    }

    fn set_mode(&self, m: &str) -> Result<()> {
        self.write_text(&self.state_dir.join("mode"), &format!("{m}\n"), 0o644)
    }

    fn write_text(&self, path: &Path, text: &str, mode: u32) -> Result<()> {
        if self.dry_run {
            println!("DRYRUN + write {}", path.display());
            return Ok(());
        }
        if let Some(p) = path.parent() {
            fs::create_dir_all(p)?;
        }
        let tmp = path.with_extension("tmp");
        fs::write(&tmp, text)?;
        fs::set_permissions(&tmp, fs::Permissions::from_mode(mode))?;
        fs::rename(&tmp, path)?;
        Ok(())
    }

    fn copy_file(&self, src: &Path, dst: &Path, mode: u32) -> Result<()> {
        if self.dry_run {
            println!("DRYRUN + cp {} -> {}", src.display(), dst.display());
            return Ok(());
        }
        if let Some(p) = dst.parent() {
            fs::create_dir_all(p)?;
        }
        fs::copy(src, dst).with_context(|| format!("copy {} -> {}", src.display(), dst.display()))?;
        fs::set_permissions(dst, fs::Permissions::from_mode(mode))?;
        Ok(())
    }

    fn run_cmd(&self, prog: &str, args: &[&str]) -> bool {
        if self.dry_run {
            println!("DRYRUN + {} {}", prog, args.join(" "));
            return true;
        }
        Command::new(prog)
            .args(args)
            .status()
            .map(|s| s.success())
            .unwrap_or(false)
    }
}

fn is_protected_path(path: &str) -> bool {
    let lower = path.to_ascii_lowercase();
    ["klipp", "moonraker", "k2ctl", "dropbear", "nginx"]
        .iter()
        .any(|k| lower.contains(k))
}

fn pids_of_exact(proc_root: &Path, bin_path: &str) -> Vec<u32> {
    let want_base = Path::new(bin_path)
        .file_name()
        .and_then(|s| s.to_str())
        .unwrap_or(bin_path);
    let want_comm: String = want_base.chars().take(15).collect();
    let Ok(entries) = fs::read_dir(proc_root) else {
        return Vec::new();
    };
    let my_pid = std::process::id();
    let mut pids = Vec::new();
    for ent in entries.flatten() {
        let Ok(pid) = ent.file_name().to_string_lossy().parse::<u32>() else {
            continue;
        };
        if pid == my_pid {
            continue;
        }
        let comm = fs::read_to_string(ent.path().join("comm"))
            .unwrap_or_default()
            .trim()
            .to_string();
        if comm != want_comm {
            continue;
        }
        let exe = fs::read_link(ent.path().join("exe"))
            .map(|p| p.to_string_lossy().into_owned())
            .unwrap_or_default();
        let argv0 = fs::read(ent.path().join("cmdline"))
            .ok()
            .and_then(|b| b.split(|c| *c == 0).next().map(|s| String::from_utf8_lossy(s).into_owned()))
            .unwrap_or_default();
        if exe == bin_path || argv0 == bin_path || argv0 == want_base {
            pids.push(pid);
        }
    }
    pids
}

fn pids_by_comm_prefix(proc_root: &Path, comm_prefix: &str, arg_needle: Option<&str>) -> Vec<u32> {
    let Ok(entries) = fs::read_dir(proc_root) else {
        return Vec::new();
    };
    let mut pids = Vec::new();
    for ent in entries.flatten() {
        let Ok(pid) = ent.file_name().to_string_lossy().parse::<u32>() else {
            continue;
        };
        let comm = fs::read_to_string(ent.path().join("comm"))
            .unwrap_or_default()
            .trim()
            .to_string();
        if !comm.starts_with(comm_prefix) {
            continue;
        }
        if let Some(needle) = arg_needle {
            let cmd = fs::read(ent.path().join("cmdline"))
                .map(|b| String::from_utf8_lossy(&b).replace('\0', " "))
                .unwrap_or_default();
            if !cmd.contains(needle) {
                continue;
            }
        }
        pids.push(pid);
    }
    pids
}

fn stop_path(ctx: &Ctx, bin_path: &str, force_kill: bool) -> Result<()> {
    if is_protected_path(bin_path) {
        bail!("refusing to stop protected process {bin_path}");
    }
    let proc_root = ctx.on_root("proc");
    let pids = pids_of_exact(&proc_root, bin_path);
    if pids.is_empty() {
        return Ok(());
    }
    let sig = if force_kill { "-KILL" } else { "-TERM" };
    for pid in &pids {
        let p = pid.to_string();
        ctx.run_cmd("kill", &[sig, &p]);
    }
    if ctx.dry_run || force_kill {
        return Ok(());
    }
    for _ in 0..3 {
        if pids_of_exact(&proc_root, bin_path).is_empty() {
            return Ok(());
        }
        std::thread::sleep(Duration::from_secs(1));
    }
    for pid in pids_of_exact(&proc_root, bin_path) {
        let p = pid.to_string();
        ctx.run_cmd("kill", &["-KILL", &p]);
    }
    Ok(())
}

fn port_listening(proc_root: &Path, port: u16) -> bool {
    let hex_suffix = format!(":{port:04X}");
    for name in ["net/tcp", "net/tcp6"] {
        let Ok(txt) = fs::read_to_string(proc_root.join(name)) else {
            continue;
        };
        for line in txt.lines().skip(1) {
            let cols: Vec<&str> = line.split_whitespace().collect();
            if cols.len() >= 4 && cols[1].ends_with(&hex_suffix) && cols[3] == "0A" {
                return true;
            }
        }
    }
    false
}

fn build_hosts_block() -> String {
    let mut s = String::new();
    s.push_str(HOSTS_BEGIN);
    s.push('\n');
    for h in CLOUD_HOSTS {
        s.push_str(&format!("0.0.0.0 {h}\n:: {h}\n"));
    }
    s.push_str(HOSTS_END);
    s.push('\n');
    s
}

fn strip_hosts_block(content: &str) -> String {
    let mut out = Vec::new();
    let mut inside = false;
    for line in content.lines() {
        if line.trim() == HOSTS_BEGIN {
            inside = true;
            continue;
        }
        if line.trim() == HOSTS_END {
            inside = false;
            continue;
        }
        if !inside {
            out.push(line);
        }
    }
    let mut joined = out.join("\n");
    if !joined.is_empty() && !joined.ends_with('\n') {
        joined.push('\n');
    }
    joined
}

fn hosts_has_block(hosts_path: &Path) -> bool {
    fs::read_to_string(hosts_path)
        .map(|s| s.contains(HOSTS_BEGIN) && s.contains(HOSTS_END))
        .unwrap_or(false)
}

fn apply_hosts_block(ctx: &Ctx) -> Result<()> {
    let hosts_path = ctx.on_root("etc/hosts");
    if fs::symlink_metadata(&hosts_path)
        .map(|m| m.file_type().is_symlink())
        .unwrap_or(false)
    {
        return Ok(());
    }
    let existing = fs::read_to_string(&hosts_path).unwrap_or_default();
    let stripped = strip_hosts_block(&existing);
    let next = format!("{stripped}{}", build_hosts_block());
    if next != existing {
        ctx.write_text(&hosts_path, &next, 0o644)?;
    }
    Ok(())
}

fn remove_hosts_block(ctx: &Ctx) -> Result<()> {
    let hosts_path = ctx.on_root("etc/hosts");
    let Ok(existing) = fs::read_to_string(&hosts_path) else {
        return Ok(());
    };
    let stripped = strip_hosts_block(&existing);
    if stripped != existing {
        ctx.write_text(&hosts_path, &stripped, 0o644)?;
    }
    Ok(())
}

fn apply_nsswitch(ctx: &Ctx) -> Result<()> {
    let ns = ctx.on_root("etc/nsswitch.conf");
    if !ns.exists() {
        ctx.write_text(&ns, "hosts: files dns\n", 0o644)?;
        ctx.write_text(&ctx.state_dir.join("nsswitch"), "created\n", 0o644)?;
        return Ok(());
    }
    let content = fs::read_to_string(&ns)?;
    let has_files_first = content.lines().any(|l| {
        let t = l.trim();
        t.starts_with("hosts:") && t.split_whitespace().nth(1) == Some("files")
    });
    if has_files_first {
        return Ok(());
    }
    let backup = ctx.dir.join("orig/nsswitch.conf");
    if !backup.exists() {
        ctx.copy_file(&ns, &backup, 0o644)?;
        ctx.write_text(&ctx.state_dir.join("nsswitch"), "backup\n", 0o644)?;
    }
    let mut saw_hosts = false;
    let mut lines: Vec<String> = content
        .lines()
        .map(|l| {
            if l.trim_start().starts_with("hosts:") {
                saw_hosts = true;
                "hosts: files dns".to_string()
            } else {
                l.to_string()
            }
        })
        .collect();
    if !saw_hosts {
        lines.push("hosts: files dns".to_string());
    }
    ctx.write_text(&ns, &(lines.join("\n") + "\n"), 0o644)
}

fn remove_nsswitch(ctx: &Ctx) -> Result<()> {
    let mark = ctx.state_dir.join("nsswitch");
    let Ok(how) = fs::read_to_string(&mark) else {
        return Ok(());
    };
    let ns = ctx.on_root("etc/nsswitch.conf");
    match how.trim() {
        "created" if !ctx.dry_run => {
            let _ = fs::remove_file(&ns);
        }
        "backup" => {
            let backup = ctx.dir.join("orig/nsswitch.conf");
            if backup.exists() {
                ctx.copy_file(&backup, &ns, 0o644)?;
                if !ctx.dry_run {
                    let _ = fs::remove_file(&backup);
                }
            }
        }
        _ => {}
    }
    if !ctx.dry_run {
        let _ = fs::remove_file(&mark);
    }
    Ok(())
}

fn apply_routes(ctx: &Ctx) {
    for ip in BLOCK_IPS {
        let _ = ctx.run_cmd("ip", &["route", "replace", "unreachable", &format!("{ip}/32")]);
    }
}

fn remove_routes(ctx: &Ctx) {
    for ip in BLOCK_IPS {
        let _ = ctx.run_cmd("ip", &["route", "del", "unreachable", &format!("{ip}/32")]);
    }
}

async fn moonraker_get(http: &reqwest::Client, base: &str, path: &str) -> Result<Value> {
    let url = format!("{base}{path}");
    let v: Value = http.get(&url).send().await?.error_for_status()?.json().await?;
    Ok(v.get("result").cloned().unwrap_or(Value::Null))
}

async fn print_state(http: &reqwest::Client, base: &str) -> Option<String> {
    let v = moonraker_get(http, base, "/printer/objects/query?print_stats")
        .await
        .ok()?;
    v.pointer("/status/print_stats/state")
        .and_then(|s| s.as_str())
        .map(ToOwned::to_owned)
}

async fn require_idle(ctx: &Ctx, http: &reqwest::Client) -> Result<()> {
    if let Some(st) = print_state(http, &ctx.moonraker).await {
        if st == "printing" || st == "paused" {
            bail!("printer is {st}. Refusing while a print is active.");
        }
    }
    Ok(())
}

fn keepers(ctx: &Ctx) -> String {
    let proc_root = ctx.on_root("proc");
    let klippy_pid = fs::read_to_string(ctx.on_root("var/run/klippy.pid"))
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|p| !p.is_empty() && proc_root.join(p).exists())
        .unwrap_or_else(|| "none".into());
    let moon_pid = pids_by_comm_prefix(&proc_root, "python", Some("moonraker.py"))
        .first()
        .map(|p| p.to_string())
        .unwrap_or_else(|| "none".into());
    let k2ctl_pid = pids_of_exact(&proc_root, "/mnt/UDISK/k2ctl/k2ctl")
        .first()
        .map(|p| p.to_string())
        .unwrap_or_else(|| "none".into());
    format!("klippy={klippy_pid} moonraker={moon_pid} k2ctl={k2ctl_pid}")
}

#[derive(Debug, Default)]
struct KlipperQuery {
    objects: HashSet<String>,
    macros: HashSet<String>,
    cmds: HashSet<String>,
}

async fn query_klipper(http: &reqwest::Client, base: &str) -> Result<KlipperQuery> {
    let mut out = KlipperQuery::default();
    let objs = moonraker_get(http, base, "/printer/objects/list").await?;
    if let Some(arr) = objs.get("objects").and_then(|v| v.as_array()) {
        for item in arr {
            if let Some(s) = item.as_str() {
                let lower = s.to_ascii_lowercase();
                out.objects.insert(lower.clone());
                if let Some(m) = lower.strip_prefix("gcode_macro ") {
                    out.macros.insert(m.trim().to_ascii_uppercase());
                }
            }
        }
    }
    let help = moonraker_get(http, base, "/printer/gcode/help").await?;
    if let Some(obj) = help.as_object() {
        for k in obj.keys() {
            out.cmds.insert(k.to_ascii_uppercase());
        }
    }
    Ok(out)
}

fn extract_macros_from_cfg(text: &str) -> Vec<String> {
    text.lines()
        .filter_map(|line| {
            let trimmed = line.trim();
            let rest = trimmed.strip_prefix("[gcode_macro ")?;
            let name = rest.strip_suffix(']')?.trim();
            if name.is_empty() {
                None
            } else {
                Some(name.to_string())
            }
        })
        .collect()
}

fn klipper_verdict(
    name: &str,
    klib_dir: &Path,
    printer_cfg_path: &Path,
    state_dir: &Path,
    query: &KlipperQuery,
) -> String {
    let lib_file = klib_dir.join(format!("{name}.cfg"));
    let Ok(lib_text) = fs::read_to_string(&lib_file) else {
        return format!("missing: {name}.cfg is not in this install");
    };
    let printer_cfg = fs::read_to_string(printer_cfg_path).unwrap_or_default();
    let inc_line = format!("[include {name}.cfg]");
    let inc_present = printer_cfg.lines().any(|l| l.trim() == inc_line);

    if name == "k2cam-m5001" && !inc_present {
        for obj in STOCK_MODULE_OBJECTS {
            if query.objects.contains(*obj) {
                return format!(
                    "conflict: stock Creality Klipper modules are loaded ({obj}) and define M5001"
                );
            }
        }
    }

    let kcfg_dir = printer_cfg_path.parent().unwrap_or_else(|| Path::new("."));
    let rename_existing = lib_text.lines().any(|l| l.trim_start().starts_with("rename_existing:"));
    let macros = extract_macros_from_cfg(&lib_text);
    for m in &macros {
        let up = m.to_ascii_uppercase();
        if let Ok(entries) = fs::read_dir(kcfg_dir) {
            for ent in entries.flatten() {
                let p = ent.path();
                if p.extension().and_then(|s| s.to_str()) != Some("cfg") {
                    continue;
                }
                if p.file_name().and_then(|s| s.to_str()) == Some(&format!("{name}.cfg")) {
                    continue;
                }
                if let Ok(txt) = fs::read_to_string(&p) {
                    if extract_macros_from_cfg(&txt)
                        .iter()
                        .any(|x| x.eq_ignore_ascii_case(m))
                    {
                        return format!(
                            "conflict: {up} is already defined in {}",
                            p.file_name().unwrap_or_default().to_string_lossy()
                        );
                    }
                }
            }
        }
        if inc_present {
            continue;
        }
        if query.macros.contains(&up) {
            if kcfg_dir.join(format!("{name}.cfg")).exists()
                || state_dir.join(format!("klipper-{name}")).exists()
            {
                return format!(
                    "loaded-old: {up} is still loaded from an earlier include until power cycle"
                );
            }
            return format!("conflict: running Klipper already defines macro {up}");
        }
        if !rename_existing && query.cmds.contains(&up) {
            return format!("conflict: running Klipper already has command {up}");
        }
    }

    if inc_present {
        if let Some(first) = macros.first() {
            if query.macros.contains(&first.to_ascii_uppercase()) {
                return "included: in printer.cfg and loaded".into();
            }
        }
        return "included: in printer.cfg, Klipper loads it at next power cycle".into();
    }
    format!(
        "free: {} not defined anywhere, can be enabled",
        macros.join(" ")
    )
}

fn normalize_inc(raw: &str) -> Result<&'static str> {
    match raw {
        "k2core_hook" | "k2core-hook" | "k2core_hook.cfg" => Ok("k2core_hook"),
        "k2cam" | "k2cam.cfg" => Ok("k2cam"),
        "k2cam-m5001" | "k2cam_m5001" | "m5001" | "k2cam-m5001.cfg" => Ok("k2cam-m5001"),
        _ => bail!("unknown include {raw}"),
    }
}

fn svc_present(ctx: &Ctx, svc: &str) -> bool {
    ctx.on_root(&format!("etc/init.d/{svc}")).exists()
}

fn svc_enabled(ctx: &Ctx, svc: &str) -> bool {
    let p = ctx.on_root(&format!("etc/init.d/{svc}"));
    if !p.exists() {
        return false;
    }
    Command::new(&p)
        .arg("enabled")
        .status()
        .map(|s| s.success())
        .unwrap_or(false)
}

fn svc_cmd(ctx: &Ctx, svc: &str, action: &str) {
    let p = ctx.on_root(&format!("etc/init.d/{svc}"));
    if !p.exists() {
        return;
    }
    let ps = p.to_string_lossy().into_owned();
    let _ = ctx.run_cmd(&ps, &[action]);
}

async fn cmd_status(ctx: &Ctx, http: &reqwest::Client) -> Result<()> {
    println!("openk2 status");
    let installed = ctx.dir.join("bin/openk2").exists();
    if installed {
        let ver = fs::read_to_string(ctx.dir.join("VERSION"))
            .map(|s| format!(" ({})", s.trim()))
            .unwrap_or_default();
        println!("  installed:        yes{ver} at {}", ctx.dir.display());
    } else {
        println!("  installed:        no");
    }
    println!("  mode:             {}", ctx.mode());
    let st = print_state(http, &ctx.moonraker)
        .await
        .unwrap_or_else(|| "Moonraker did not answer".into());
    println!("  print_stats:      {st}");
    println!(
        "  /etc/init.d/openk2: present {}, autostart {}",
        if svc_present(ctx, "openk2") { "yes" } else { "no" },
        if svc_enabled(ctx, "openk2") { "yes" } else { "no" }
    );
    let proc_root = ctx.on_root("proc");
    for d in OUR_DAEMONS {
        let p = ctx.dir.join("bin").join(d);
        if p.exists() {
            let pids = pids_of_exact(&proc_root, &p.to_string_lossy());
            if let Some(pid) = pids.first() {
                println!("  {d}: running pid {pid}");
            } else {
                println!("  {d}: installed, not running");
            }
        }
    }
    println!("  stock autostart:");
    for s in ALL_STOCK_SERVICES {
        if svc_present(ctx, s) {
            println!("    {s}: {}", if svc_enabled(ctx, s) { "yes" } else { "no" });
        }
    }
    let mut seen_running = HashSet::new();
    let mut running = Vec::new();
    for s in STOCK_DAEMONS {
        if !pids_of_exact(&proc_root, s).is_empty() && seen_running.insert(*s) {
            running.push(*s);
        }
    }
    println!(
        "  stock running:    {}",
        if running.is_empty() {
            "none of the ones switch stops".into()
        } else {
            running.join(" ")
        }
    );
    println!(
        "  watchdog Monitor: {}",
        if pids_of_exact(&proc_root, "/usr/bin/Monitor").is_empty() {
            "no"
        } else {
            "yes"
        }
    );
    println!(
        "  hosts block:      {}",
        if hosts_has_block(&ctx.on_root("etc/hosts")) {
            "yes"
        } else {
            "no"
        }
    );
    println!(
        "  adb TCP 5037:     listening {}",
        if port_listening(&proc_root, 5037) { "yes" } else { "no" }
    );
    println!("  keepers:          {}", keepers(ctx));
    Ok(())
}

async fn cmd_install(ctx: &Ctx, http: &reqwest::Client, src: Option<PathBuf>) -> Result<()> {
    let src_dir = match src {
        Some(p) => p,
        None => std::env::current_exe()?
            .parent()
            .and_then(|p| p.parent())
            .map(Path::to_path_buf)
            .context("resolve bundle root")?,
    };
    if !src_dir.join("bin/openk2").exists() || !src_dir.join("etc/openk2.init").exists() {
        bail!("{} is not an openk2 bundle (needs bin/openk2 and etc/openk2.init)", src_dir.display());
    }
    require_idle(ctx, http).await?;
    for sub in ["bin", "etc", "orig", "log", "state", "ota"] {
        if !ctx.dry_run {
            fs::create_dir_all(ctx.dir.join(sub))?;
        }
    }
    if let Ok(entries) = fs::read_dir(src_dir.join("bin")) {
        for ent in entries.flatten() {
            if ent.path().is_file() {
                ctx.copy_file(&ent.path(), &ctx.dir.join("bin").join(ent.file_name()), 0o755)?;
            }
        }
    }
    for name in ["openk2.init", "openk2.conf.example", "61-openk2-camera"] {
        let p = src_dir.join("etc").join(name);
        if p.exists() {
            ctx.copy_file(&p, &ctx.dir.join("etc").join(name), 0o644)?;
        }
    }
    if let Ok(entries) = fs::read_dir(src_dir.join("klipper")) {
        for ent in entries.flatten() {
            if ent.path().is_file() {
                ctx.copy_file(
                    &ent.path(),
                    &ctx.dir.join("klipper").join(ent.file_name()),
                    0o644,
                )?;
            }
        }
    }
    if src_dir.join("VERSION").exists() {
        ctx.copy_file(&src_dir.join("VERSION"), &ctx.dir.join("VERSION"), 0o644)?;
    }
    let init_dst = ctx.on_root("etc/init.d/openk2");
    ctx.copy_file(&src_dir.join("etc/openk2.init"), &init_dst, 0o755)?;
    let sbin_link = ctx.on_root("usr/sbin/openk2");
    if !ctx.dry_run {
        if let Some(p) = sbin_link.parent() {
            fs::create_dir_all(p)?;
        }
        let _ = fs::remove_file(&sbin_link);
        std::os::unix::fs::symlink(ctx.dir.join("bin/openk2"), &sbin_link)?;
    }
    if !ctx.state_dir.join("mode").exists() {
        ctx.set_mode("stock")?;
    }
    if ctx.mode() == "open" {
        svc_cmd(ctx, "openk2", "restart");
    }
    Ok(())
}

async fn cmd_switch(ctx: &Ctx, http: &reqwest::Client) -> Result<()> {
    if !ctx.dir.join("bin/k2core").exists() {
        bail!("{}/bin/k2core is missing", ctx.dir.display());
    }
    require_idle(ctx, http).await?;
    let enabled_before = ctx.state_dir.join("enabled.before");
    if !enabled_before.exists() {
        let enabled: Vec<&str> = ALL_STOCK_SERVICES
            .iter()
            .copied()
            .filter(|s| svc_enabled(ctx, s))
            .collect();
        ctx.write_text(&enabled_before, &(enabled.join(" ") + "\n"), 0o644)?;
    }
    ctx.set_mode("open")?;
    for s in ["app", "webrtc", "device_manager", "refresh_device_status"] {
        svc_cmd(ctx, s, "disable");
    }
    svc_cmd(ctx, "app", "stop");
    stop_path(ctx, "/usr/bin/Monitor", true)?;
    svc_cmd(ctx, "webrtc", "stop");
    svc_cmd(ctx, "device_manager", "stop");
    if ctx.dir.join("bin/k2cam").exists() && ctx.dir.join("etc/61-openk2-camera").exists() {
        ctx.copy_file(
            &ctx.dir.join("etc/61-openk2-camera"),
            &ctx.on_root("etc/hotplug.d/usb/61-openk2-camera"),
            0o644,
        )?;
    }
    for s in STOCK_DAEMONS {
        stop_path(ctx, s, *s == "/usr/bin/Monitor")?;
    }
    apply_hosts_block(ctx)?;
    apply_nsswitch(ctx)?;
    apply_routes(ctx);
    svc_cmd(ctx, "openk2", "enable");
    svc_cmd(ctx, "openk2", "start");
    println!("switch complete. keepers: {}", keepers(ctx));
    Ok(())
}

async fn cmd_revert(ctx: &Ctx, http: &reqwest::Client) -> Result<()> {
    require_idle(ctx, http).await?;
    svc_cmd(ctx, "openk2", "disable");
    svc_cmd(ctx, "openk2", "stop");
    for d in OUR_DAEMONS {
        if *d == "k2ctl" {
            continue;
        }
        let path = ctx.dir.join("bin").join(d);
        stop_path(ctx, &path.to_string_lossy(), false)?;
    }
    remove_routes(ctx);
    remove_nsswitch(ctx)?;
    remove_hosts_block(ctx)?;
    let cam_guard = ctx.on_root("etc/hotplug.d/usb/61-openk2-camera");
    if cam_guard.exists() && !ctx.dry_run {
        let _ = fs::remove_file(&cam_guard);
    }
    if let Ok(en) = fs::read_to_string(ctx.state_dir.join("enabled.before")) {
        for s in en.split_whitespace() {
            svc_cmd(ctx, s, "enable");
            svc_cmd(ctx, s, "start");
        }
        if !ctx.dry_run {
            let _ = fs::remove_file(ctx.state_dir.join("enabled.before"));
        }
    }
    ctx.set_mode("stock")?;
    println!("revert complete. keepers: {}", keepers(ctx));
    Ok(())
}

async fn cmd_uninstall(ctx: &Ctx, http: &reqwest::Client) -> Result<()> {
    if ctx.mode() != "stock" {
        cmd_revert(ctx, http).await?;
    } else {
        require_idle(ctx, http).await?;
    }
    svc_cmd(ctx, "openk2", "disable");
    if !ctx.dry_run {
        let _ = fs::remove_file(ctx.on_root("etc/init.d/openk2"));
        let _ = fs::remove_file(ctx.on_root("usr/sbin/openk2"));
        for sub in ["bin", "etc", "klipper", "state", "VERSION"] {
            let p = ctx.dir.join(sub);
            if p.is_dir() {
                let _ = fs::remove_dir_all(&p);
            } else if p.exists() {
                let _ = fs::remove_file(&p);
            }
        }
    }
    println!("openk2 uninstalled");
    Ok(())
}

fn cmd_boot(ctx: &Ctx) -> Result<()> {
    // Always run update-awareness and autofix first, even in stock mode.
    let _ = heal_all_sync(ctx);
    if ctx.mode() != "open" {
        return Ok(());
    }
    apply_hosts_block(ctx)?;
    apply_nsswitch(ctx)?;
    apply_routes(ctx);
    for s in STOCK_DAEMONS {
        stop_path(ctx, s, *s == "/usr/bin/Monitor")?;
    }
    let load_done = ctx.on_root("tmp/load_done");
    if !load_done.exists() && !ctx.dry_run {
        let _ = fs::write(&load_done, b"");
    }
    Ok(())
}

const STOCK_KLIPPER_CFGS: &[&str] = &[
    "sensorless.cfg",
    "gcode_macro.cfg",
    "printer_params.cfg",
    "box.cfg",
    "motor_control.cfg",
];

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
struct FirmwareGuardState {
    current_version: String,
    previous_version: Option<String>,
    active_slot: Option<String>,
    updated_detected: bool,
    checked_at: String,
    last_update_at: Option<String>,
    autofixes: Vec<String>,
    vaulted_includes: Vec<String>,
}

fn read_cmd_trimmed(prog: &str, args: &[&str]) -> Option<String> {
    let out = Command::new(prog).args(args).output().ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
    if s.is_empty() { None } else { Some(s) }
}

fn detect_firmware_version(ctx: &Ctx) -> (String, Option<String>) {
    let ver = read_cmd_trimmed("fw_printenv", &["-n", "version"])
        .or_else(|| {
            let rel = fs::read_to_string(ctx.on_root("etc/openwrt_release")).ok()?;
            rel.lines().find_map(|l| {
                l.strip_prefix("DISTRIB_INFO=")
                    .map(|v| v.trim().trim_matches('\'').trim_matches('"').to_string())
            })
        })
        .unwrap_or_else(|| "unknown".into());
    let slot = read_cmd_trimmed("fw_printenv", &["-n", "root_partition"]);
    (ver, slot)
}

fn is_stock_klipper_cfg(name: &str) -> bool {
    STOCK_KLIPPER_CFGS.iter().any(|s| s.eq_ignore_ascii_case(name))
}

fn heal_klipper_includes(ctx: &Ctx, autofixes: &mut Vec<String>, vaulted: &mut Vec<String>) -> bool {
    let mut repaired_include = false;
    let Ok(cfg_text) = fs::read_to_string(&ctx.printer_cfg) else {
        return false;
    };
    let cfg_dir = ctx
        .printer_cfg
        .parent()
        .map(Path::to_path_buf)
        .unwrap_or_else(|| PathBuf::from("."));
    let vault_dir = ctx.dir.join("klipper-vault");
    let lib_dir = ctx.dir.join("klipper");
    if !ctx.dry_run {
        let _ = fs::create_dir_all(&vault_dir);
    }

    let mut cfg_changed = false;
    let mut new_lines: Vec<String> = Vec::new();
    for line in cfg_text.lines() {
        let trimmed = line.trim();
        let maybe_inc = if !trimmed.starts_with('#') && !trimmed.starts_with(';') {
            trimmed
                .strip_prefix("[include ")
                .and_then(|rest| rest.strip_suffix(']'))
                .map(str::trim)
        } else {
            None
        };
        let Some(inc_name) = maybe_inc else {
            new_lines.push(line.to_string());
            continue;
        };
        if inc_name.contains('*') || inc_name.contains('?') {
            new_lines.push(line.to_string());
            continue;
        }
        let target = cfg_dir.join(inc_name);
        if target.exists() {
            if !is_stock_klipper_cfg(inc_name) {
                let vault_copy = vault_dir.join(inc_name);
                let needs_backup = match (fs::read(&target), fs::read(&vault_copy)) {
                    (Ok(src_b), Ok(dst_b)) => src_b != dst_b,
                    (Ok(_), Err(_)) => true,
                    _ => false,
                };
                if needs_backup {
                    if let Err(e) = ctx.copy_file(&target, &vault_copy, 0o644) {
                        eprintln!("openk2 heal: backup {inc_name} failed: {e}");
                    }
                }
                if !vaulted.iter().any(|v| v == inc_name) {
                    vaulted.push(inc_name.to_string());
                }
            }
            new_lines.push(line.to_string());
            continue;
        }

        // Missing include: try restoring from klipper-vault/, then klipper/.
        let vault_src = vault_dir.join(inc_name);
        let lib_src = lib_dir.join(inc_name);
        let restored_from = if vault_src.exists() {
            Some((vault_src, "klipper-vault"))
        } else if lib_src.exists() {
            Some((lib_src, "klipper"))
        } else {
            None
        };
        if let Some((src, label)) = restored_from {
            if ctx.copy_file(&src, &target, 0o644).is_ok() {
                autofixes.push(format!("restored missing include {inc_name} from {label}"));
                if !vaulted.iter().any(|v| v == inc_name) {
                    vaulted.push(inc_name.to_string());
                }
                repaired_include = true;
            }
            new_lines.push(line.to_string());
        } else {
            // No backup exists: comment out the broken include so Klipper cannot halt on boot.
            new_lines.push(format!("# openk2-autofix: missing after firmware update: {trimmed}"));
            cfg_changed = true;
            repaired_include = true;
            autofixes.push(format!("commented out missing include {inc_name} in printer.cfg"));
        }
    }

    if cfg_changed {
        let backup = cfg_dir.join("printer.cfg.before-autofix");
        if !backup.exists() {
            let _ = ctx.copy_file(&ctx.printer_cfg, &backup, 0o644);
        }
        let mut updated = new_lines.join("\n");
        updated.push('\n');
        let _ = ctx.write_text(&ctx.printer_cfg, &updated, 0o644);
    }

    repaired_include
}

fn heal_system_overlay(ctx: &Ctx, autofixes: &mut Vec<String>) {
    // Restore port-443 bind shim if firmware update wiped /lib or /etc/ld.so.preload.
    let shim_src = ctx.on_root("mnt/UDISK/k2ctl/bindshim.so");
    if shim_src.exists() {
        let shim_dst = ctx.on_root("lib/k2ctl-bindshim.so");
        if !shim_dst.exists() && ctx.copy_file(&shim_src, &shim_dst, 0o644).is_ok() {
            autofixes.push("restored /lib/k2ctl-bindshim.so".into());
        }
        let preload = ctx.on_root("etc/ld.so.preload");
        let existing = fs::read_to_string(&preload).unwrap_or_default();
        if !existing.lines().any(|l| l.trim() == "/lib/k2ctl-bindshim.so") {
            let mut next = existing;
            if !next.is_empty() && !next.ends_with('\n') {
                next.push('\n');
            }
            next.push_str("/lib/k2ctl-bindshim.so\n");
            if ctx.write_text(&preload, &next, 0o644).is_ok() {
                autofixes.push("restored /etc/ld.so.preload entry for k2ctl-bindshim.so".into());
            }
        }
    }

    // Restore init scripts from /mnt/UDISK/openk2/etc/ if wiped.
    for init_name in ["openk2", "openk2-heal", "k2ctl"] {
        let src = ctx.dir.join("etc").join(format!("{init_name}.init"));
        let dst = ctx.on_root(&format!("etc/init.d/{init_name}"));
        if src.exists() && !dst.exists() && ctx.copy_file(&src, &dst, 0o755).is_ok() {
            autofixes.push(format!("restored /etc/init.d/{init_name}"));
            svc_cmd(ctx, init_name, "enable");
        }
    }

    // Restore /usr/sbin/openk2 symlink if missing.
    let sbin_link = ctx.on_root("usr/sbin/openk2");
    let openk2_bin = ctx.dir.join("bin/openk2");
    if openk2_bin.exists() && !sbin_link.exists() && !ctx.dry_run {
        if let Some(p) = sbin_link.parent() {
            let _ = fs::create_dir_all(p);
        }
        if std::os::unix::fs::symlink(&openk2_bin, &sbin_link).is_ok() {
            autofixes.push("restored /usr/sbin/openk2 symlink".into());
        }
    }

    // In open mode, keep stock Creality services disabled and openk2 services enabled.
    if ctx.mode() == "open" {
        for s in ["app", "webrtc", "device_manager", "refresh_device_status"] {
            if svc_present(ctx, s) && svc_enabled(ctx, s) {
                svc_cmd(ctx, s, "disable");
                autofixes.push(format!("disabled stock service {s} (open mode)"));
            }
        }
        for s in ["openk2-heal", "openk2", "k2ctl"] {
            if svc_present(ctx, s) && !svc_enabled(ctx, s) {
                svc_cmd(ctx, s, "enable");
                autofixes.push(format!("re-enabled service {s}"));
            }
        }
    }
}

fn heal_all_sync(ctx: &Ctx) -> (FirmwareGuardState, bool) {
    let state_path = ctx.state_dir.join("last_fw.json");
    let prev: Option<FirmwareGuardState> = fs::read_to_string(&state_path)
        .ok()
        .and_then(|s| serde_json::from_str(&s).ok());
    let (cur_ver, active_slot) = detect_firmware_version(ctx);
    let now = now_iso();

    let (previous_version, updated_detected, last_update_at) = match &prev {
        Some(p) if p.current_version != cur_ver => {
            (Some(p.current_version.clone()), true, Some(now.clone()))
        }
        Some(p) => (p.previous_version.clone(), false, p.last_update_at.clone()),
        None => (None, false, None),
    };

    let mut autofixes: Vec<String> = Vec::new();
    let mut vaulted_includes: Vec<String> = Vec::new();
    let repaired_include = heal_klipper_includes(ctx, &mut autofixes, &mut vaulted_includes);
    heal_system_overlay(ctx, &mut autofixes);

    if updated_detected {
        autofixes.insert(
            0,
            format!(
                "firmware update detected: {} -> {}",
                previous_version.as_deref().unwrap_or("unknown"),
                cur_ver
            ),
        );
    }

    let state = FirmwareGuardState {
        current_version: cur_ver,
        previous_version,
        active_slot,
        updated_detected,
        checked_at: now,
        last_update_at,
        autofixes,
        vaulted_includes,
    };

    if let Ok(json) = serde_json::to_string_pretty(&state) {
        let _ = ctx.write_text(&state_path, &(json + "\n"), 0o644);
    }
    (state, repaired_include)
}

async fn cmd_heal(ctx: &Ctx, http: &reqwest::Client, recover_klipper: bool) -> Result<()> {
    let (mut state, repaired_include) = heal_all_sync(ctx);
    if recover_klipper && repaired_include {
        if let Ok(info) = moonraker_get(http, &ctx.moonraker, "/printer/info").await {
            let st = info.get("state").and_then(|v| v.as_str()).unwrap_or("");
            let msg = info
                .get("state_message")
                .and_then(|v| v.as_str())
                .unwrap_or("");
            if st == "error" && msg.contains("Include file") {
                if ctx.run_cmd("/etc/init.d/klipper", &["restart"]) {
                    state
                        .autofixes
                        .push("restarted klipper after restoring missing include".into());
                    let state_path = ctx.state_dir.join("last_fw.json");
                    if let Ok(json) = serde_json::to_string_pretty(&state) {
                        let _ = ctx.write_text(&state_path, &(json + "\n"), 0o644);
                    }
                }
            }
        }
    }
    println!("{}", serde_json::to_string_pretty(&state)?);
    Ok(())
}

fn cmd_camera_guard(ctx: &Ctx) -> Result<()> {
    if ctx.mode() != "open" || !ctx.dir.join("bin/k2cam").exists() {
        return Ok(());
    }
    for _ in 0..30 {
        stop_path(ctx, "/usr/bin/cam_app", true)?;
        stop_path(ctx, "/usr/bin/webrtc_local", true)?;
        if ctx.dry_run {
            break;
        }
        std::thread::sleep(Duration::from_secs(1));
    }
    Ok(())
}

async fn cmd_klipper_check(ctx: &Ctx, http: &reqwest::Client) -> Result<()> {
    println!("openk2 klipper-check (read only, nothing is changed)");
    if !ctx.printer_cfg.exists() {
        println!("  no {}", ctx.printer_cfg.display());
        return Ok(());
    }
    let q = query_klipper(http, &ctx.moonraker).await?;
    let klib = ctx.dir.join("klipper");
    for inc in KLIPPER_INCLUDES {
        println!(
            "  {inc}.cfg: {}",
            klipper_verdict(inc, &klib, &ctx.printer_cfg, &ctx.state_dir, &q)
        );
    }
    Ok(())
}

async fn cmd_klipper_enable(
    ctx: &Ctx,
    http: &reqwest::Client,
    names: &[String],
) -> Result<()> {
    if ctx.mode() != "open" {
        bail!("mode is stock. switch first.");
    }
    require_idle(ctx, http).await?;
    let q = query_klipper(http, &ctx.moonraker).await?;
    let klib = ctx.dir.join("klipper");
    let kcfg_dir = ctx
        .printer_cfg
        .parent()
        .map(Path::to_path_buf)
        .unwrap_or_else(|| PathBuf::from("."));
    let mut expanded = Vec::new();
    for raw in names {
        if raw == "all" {
            expanded.extend(["k2core_hook", "k2cam"]);
        } else {
            expanded.push(normalize_inc(raw)?);
        }
    }
    for name in expanded {
        let v = klipper_verdict(name, &klib, &ctx.printer_cfg, &ctx.state_dir, &q);
        if v.starts_with("included:") {
            println!("{name}.cfg: {v}");
            continue;
        }
        if !v.starts_with("free:") {
            bail!("cannot enable {name}.cfg: {v}");
        }
        ctx.copy_file(
            &klib.join(format!("{name}.cfg")),
            &kcfg_dir.join(format!("{name}.cfg")),
            0o644,
        )?;
        ctx.write_text(&ctx.state_dir.join(format!("klipper-{name}")), "enabled\n", 0o644)?;
        let cfg = fs::read_to_string(&ctx.printer_cfg)?;
        let comment = format!("# openk2: optional include, removed by: openk2 klipper-disable {name}");
        let inc = format!("[include {name}.cfg]");
        let mut inserted = false;
        let mut out = Vec::new();
        for line in cfg.lines() {
            if !inserted && line.starts_with("#*# <") && line.contains("SAVE_CONFIG") {
                out.push(comment.as_str());
                out.push(inc.as_str());
                inserted = true;
            }
            out.push(line);
        }
        if !inserted {
            out.push(comment.as_str());
            out.push(inc.as_str());
        }
        ctx.write_text(&ctx.printer_cfg, &(out.join("\n") + "\n"), 0o644)?;
        println!("{name}.cfg enabled (takes effect next Klipper power cycle)");
    }
    Ok(())
}

async fn cmd_klipper_disable(
    ctx: &Ctx,
    http: &reqwest::Client,
    names: &[String],
) -> Result<()> {
    require_idle(ctx, http).await?;
    let kcfg_dir = ctx
        .printer_cfg
        .parent()
        .map(Path::to_path_buf)
        .unwrap_or_else(|| PathBuf::from("."));
    let mut expanded = Vec::new();
    for raw in names {
        if raw == "all" {
            expanded.extend(KLIPPER_INCLUDES.iter().copied());
        } else {
            expanded.push(normalize_inc(raw)?);
        }
    }
    for name in expanded {
        if let Ok(cfg) = fs::read_to_string(&ctx.printer_cfg) {
            let comment =
                format!("# openk2: optional include, removed by: openk2 klipper-disable {name}");
            let inc = format!("[include {name}.cfg]");
            let filtered: Vec<&str> = cfg
                .lines()
                .filter(|l| l.trim() != comment && l.trim() != inc)
                .collect();
            ctx.write_text(&ctx.printer_cfg, &(filtered.join("\n") + "\n"), 0o644)?;
        }
        if !ctx.dry_run {
            let _ = fs::remove_file(ctx.state_dir.join(format!("klipper-{name}")));
            let _ = fs::remove_file(kcfg_dir.join(format!("{name}.cfg")));
        }
    }
    Ok(())
}

async fn cmd_ota(ctx: &Ctx, http: &reqwest::Client, sub: OtaCmd) -> Result<()> {
    let ops = LiveSystemOps::new(ctx.moonraker.clone());
    let mut cfg = OtaConfig {
        ota_dir: ctx.ota_dir.clone(),
        state_dir: ctx.state_dir.clone(),
        ..Default::default()
    };
    let ota_cfg_path = ctx.on_root("mnt/UDISK/k2ctl/ota.json");
    if ota_cfg_path.exists() {
        if let Ok(bytes) = fs::read(&ota_cfg_path) {
            if let Ok(loaded) = serde_json::from_slice::<OtaConfig>(&bytes) {
                cfg = loaded;
                cfg.ota_dir = ctx.ota_dir.clone();
                cfg.state_dir = ctx.state_dir.clone();
            }
        }
    }

    let cur_ver = env!("CARGO_PKG_VERSION");
    match sub {
        OtaCmd::Status => {
            let slot = detect_active_slot(&ops).await.ok();
            let pending = load_pending(&ctx.state_dir).await?;
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "current_version": cur_ver,
                    "active_slot": slot,
                    "pending_verification": pending,
                    "config": cfg,
                }))?
            );
        }
        OtaCmd::Check { manifest_url } => {
            if let Some(url) = manifest_url {
                cfg.manifest_url = url;
            }
            let res = check_for_update(http, &cfg, cur_ver).await?;
            println!("{}", serde_json::to_string_pretty(&res)?);
        }
        OtaCmd::Apply {
            path,
            no_reboot,
            yes,
        } => {
            if !yes {
                bail!("pass --yes to confirm flashing the inactive slot");
            }
            let report = if let Some(img) = path {
                apply_image(
                    &ops,
                    &img,
                    cur_ver,
                    "local",
                    &ctx.state_dir,
                    !no_reboot,
                )
                .await?
            } else {
                let Some(manifest) = check_for_update(http, &cfg, cur_ver).await? else {
                    println!("already up to date (v{cur_ver})");
                    return Ok(());
                };
                perform_ota_update(http, &ops, &cfg, cur_ver, &manifest, !no_reboot).await?
            };
            println!("{}", serde_json::to_string_pretty(&report)?);
        }
        OtaCmd::Rollback { yes, .. } => {
            if !yes {
                bail!("pass --yes to confirm switching back to the previous rootfs slot");
            }
            let slot = manual_rollback(&ops, &ctx.state_dir).await?;
            println!("rolled back boot target to slot {slot}");
        }
        OtaCmd::VerifyBoot { no_reboot } => {
            let moon_ok = moonraker_get(http, &ctx.moonraker, "/server/info").await;
            let klipper_ready = moon_ok
                .as_ref()
                .ok()
                .and_then(|v| v.get("klippy_state").and_then(|s| s.as_str()))
                == Some("ready");
            let proc_root = ctx.on_root("proc");
            let k2core_ok = !pids_of_exact(&proc_root, "/mnt/UDISK/openk2/bin/k2core").is_empty()
                || !pids_of_exact(&proc_root, "/usr/lib/openk2/bin/k2core").is_empty();
            let k2ctl_ok = !pids_of_exact(&proc_root, "/mnt/UDISK/k2ctl/k2ctl").is_empty()
                || !pids_of_exact(&proc_root, "/usr/lib/openk2/bin/k2ctl").is_empty();
            let health = BootHealth {
                klipper_ready,
                moonraker_ok: moon_ok.is_ok(),
                k2core_ok,
                k2ctl_ok,
            };
            let outcome = verify_boot(&ops, &ctx.state_dir, health, !no_reboot).await?;
            match outcome {
                BootVerifyOutcome::NoPending => println!("no pending OTA verification"),
                BootVerifyOutcome::Committed { version, slot } => {
                    println!("OTA v{version} on slot {slot} verified and committed");
                }
                BootVerifyOutcome::RetryLater {
                    slot,
                    attempts,
                    max_attempts,
                } => {
                    println!(
                        "OTA boot health incomplete on slot {slot} ({attempts}/{max_attempts}), retrying next boot"
                    );
                }
                BootVerifyOutcome::RolledBack {
                    from_slot,
                    to_slot,
                    reason,
                } => {
                    println!("OTA rolled back from {from_slot} to {to_slot}: {reason}");
                }
            }
        }
    }
    Ok(())
}

#[tokio::main]
async fn main() -> Result<()> {
    let cli = Cli::parse();
    let ctx = Ctx::from_cli(&cli);
    let http = reqwest::Client::builder()
        .timeout(Duration::from_secs(15))
        .user_agent(concat!("openk2/", env!("CARGO_PKG_VERSION")))
        .build()?;

    match cli.command {
        Cmd::Status => cmd_status(&ctx, &http).await,
        Cmd::Install { src } => cmd_install(&ctx, &http, src).await,
        Cmd::Switch => cmd_switch(&ctx, &http).await,
        Cmd::Revert => cmd_revert(&ctx, &http).await,
        Cmd::Uninstall => cmd_uninstall(&ctx, &http).await,
        Cmd::Boot => cmd_boot(&ctx),
        Cmd::Heal { recover_klipper } => cmd_heal(&ctx, &http, recover_klipper).await,
        Cmd::CameraGuard => cmd_camera_guard(&ctx),
        Cmd::KlipperCheck => cmd_klipper_check(&ctx, &http).await,
        Cmd::KlipperEnable { names } => cmd_klipper_enable(&ctx, &http, &names).await,
        Cmd::KlipperDisable { names } => cmd_klipper_disable(&ctx, &http, &names).await,
        Cmd::Ota { cmd } => cmd_ota(&ctx, &http, cmd).await,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cli_parses_all_key_subcommands() {
        let c1 = Cli::try_parse_from(["openk2", "status"]).unwrap();
        assert!(matches!(c1.command, Cmd::Status));

        let c2 = Cli::try_parse_from(["openk2", "--dry-run", "klipper-check"]).unwrap();
        assert!(c2.dry_run);
        assert!(matches!(c2.command, Cmd::KlipperCheck));

        let c3 = Cli::try_parse_from(["openk2", "ota", "verify-boot", "--no-reboot"]).unwrap();
        match c3.command {
            Cmd::Ota {
                cmd: OtaCmd::VerifyBoot { no_reboot },
            } => assert!(no_reboot),
            _ => panic!("expected ota verify-boot"),
        }

        let c4 = Cli::try_parse_from(["openk2", "ota", "apply", "--path", "/tmp/fw.img", "--yes"])
            .unwrap();
        match c4.command {
            Cmd::Ota {
                cmd: OtaCmd::Apply { path, yes, .. },
            } => {
                assert_eq!(path.unwrap(), PathBuf::from("/tmp/fw.img"));
                assert!(yes);
            }
            _ => panic!("expected ota apply"),
        }
    }

    #[test]
    fn klipper_verdict_detects_m5001_stock_conflict() {
        let dir = std::env::temp_dir().join(format!("openk2-klip-test-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let klib = dir.join("klipper");
        let cfg_dir = dir.join("config");
        let state = dir.join("state");
        fs::create_dir_all(&klib).unwrap();
        fs::create_dir_all(&cfg_dir).unwrap();
        fs::create_dir_all(&state).unwrap();

        fs::write(klib.join("k2cam-m5001.cfg"), "[gcode_macro M5001]\ngcode:\n").unwrap();
        fs::write(klib.join("k2cam.cfg"), "[gcode_macro TIMELAPSE_TAKE_FRAME]\ngcode:\n").unwrap();
        let printer_cfg = cfg_dir.join("printer.cfg");
        fs::write(&printer_cfg, "[mcu]\nserial: /dev/ttyS0\n").unwrap();

        let mut q = KlipperQuery::default();
        q.objects.insert("filament_rack".into());
        let v1 = klipper_verdict("k2cam-m5001", &klib, &printer_cfg, &state, &q);
        assert!(v1.starts_with("conflict:"), "unexpected verdict: {v1}");

        let v2 = klipper_verdict("k2cam", &klib, &printer_cfg, &state, &q);
        assert!(v2.starts_with("free:"), "unexpected verdict: {v2}");

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn hosts_block_apply_and_remove() {
        let dir = std::env::temp_dir().join(format!("openk2-hosts-test-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(dir.join("etc")).unwrap();
        fs::create_dir_all(dir.join("state")).unwrap();
        fs::write(dir.join("etc/hosts"), "127.0.0.1 localhost\n").unwrap();

        let ctx = Ctx {
            root: dir.clone(),
            dry_run: false,
            moonraker: "http://127.0.0.1:7125".into(),
            dir: dir.join("openk2"),
            state_dir: dir.join("state"),
            ota_dir: dir.join("ota"),
            printer_cfg: dir.join("printer.cfg"),
        };

        apply_hosts_block(&ctx).unwrap();
        let after = fs::read_to_string(dir.join("etc/hosts")).unwrap();
        assert!(after.contains("127.0.0.1 localhost"));
        assert!(after.contains(HOSTS_BEGIN));
        assert!(after.contains("api.crealitycloud.com"));

        remove_hosts_block(&ctx).unwrap();
        let restored = fs::read_to_string(dir.join("etc/hosts")).unwrap();
        assert!(!restored.contains(HOSTS_BEGIN));
        assert!(restored.contains("127.0.0.1 localhost"));

        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn heal_vaults_restores_and_comments_missing_includes() {
        let dir = std::env::temp_dir().join(format!("openk2-heal-test-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let cfg_dir = dir.join("config");
        let openk2_dir = dir.join("openk2");
        let state_dir = openk2_dir.join("state");
        fs::create_dir_all(&cfg_dir).unwrap();
        fs::create_dir_all(&state_dir).unwrap();
        fs::create_dir_all(dir.join("etc")).unwrap();
        fs::write(dir.join("etc/openwrt_release"), "DISTRIB_INFO='fw-1.1.8.3'\n").unwrap();

        let printer_cfg = cfg_dir.join("printer.cfg");
        fs::write(
            &printer_cfg,
            "[include box.cfg]\n[include material_guard.cfg]\n[include ghost.cfg]\n",
        )
        .unwrap();
        fs::write(cfg_dir.join("box.cfg"), "# stock\n").unwrap();
        fs::write(cfg_dir.join("material_guard.cfg"), "# guard v1\n").unwrap();

        let ctx = Ctx {
            root: dir.clone(),
            dry_run: false,
            moonraker: "http://127.0.0.1:7125".into(),
            dir: openk2_dir.clone(),
            state_dir: state_dir.clone(),
            ota_dir: openk2_dir.join("ota"),
            printer_cfg: printer_cfg.clone(),
        };

        // First heal: vaults material_guard.cfg, comments out unbacked ghost.cfg
        let (st1, repaired1) = heal_all_sync(&ctx);
        assert!(repaired1);
        assert_eq!(st1.current_version, "fw-1.1.8.3");
        assert!(!st1.updated_detected);
        assert!(openk2_dir.join("klipper-vault/material_guard.cfg").exists());
        assert!(!openk2_dir.join("klipper-vault/box.cfg").exists());
        let after1 = fs::read_to_string(&printer_cfg).unwrap();
        assert!(after1.contains("# openk2-autofix: missing after firmware update: [include ghost.cfg]"));
        assert!(cfg_dir.join("printer.cfg.before-autofix").exists());

        // Simulate firmware update wiping material_guard.cfg and changing DISTRIB_INFO
        fs::remove_file(cfg_dir.join("material_guard.cfg")).unwrap();
        fs::write(dir.join("etc/openwrt_release"), "DISTRIB_INFO='fw-1.1.9.0'\n").unwrap();

        let (st2, repaired2) = heal_all_sync(&ctx);
        assert!(repaired2);
        assert!(st2.updated_detected);
        assert_eq!(st2.previous_version.as_deref(), Some("fw-1.1.8.3"));
        assert_eq!(st2.current_version, "fw-1.1.9.0");
        assert!(cfg_dir.join("material_guard.cfg").exists());
        assert_eq!(
            fs::read_to_string(cfg_dir.join("material_guard.cfg")).unwrap(),
            "# guard v1\n"
        );
        assert!(st2.autofixes.iter().any(|m| m.contains("firmware update detected")));
        assert!(st2.autofixes.iter().any(|m| m.contains("restored missing include material_guard.cfg")));

        let _ = fs::remove_dir_all(&dir);
    }
}
