use std::collections::{BTreeMap, HashMap, HashSet};
use std::path::Path;

use anyhow::{bail, Context, Result};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct Config {
    #[serde(skip)]
    pub path: Option<String>,
    pub moonraker: MoonrakerConfig,
    pub klippy_uds: String,
    pub paths: PathsConfig,
    pub print: PrintConfig,
    pub safety: SafetyConfig,
    pub faults: FaultsConfig,
    pub wifi: WifiConfig,
    pub ntp: NtpConfig,
    pub system: SystemConfig,
    pub sound: SoundConfig,
    pub light: LightConfig,
    pub cfs: CfsConfig,
    pub feedwatch: FeedwatchConfig,
    pub unclog: UnclogConfig,
    pub devsock: DevSockConfig,
    pub ota: OtaConfig,
    pub log: LogConfig,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct MoonrakerConfig {
    pub url: String,
    pub api_key: String,
    pub reconnect_max_s: u64,
    pub call_timeout_s: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct PathsConfig {
    pub gcodes: String,
    pub state_dir: String,
    pub log_dir: String,
    pub printer_logs: String,
    pub mcu_version: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct PA {
    pub advance: f64,
    pub smooth_time: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct PrintConfig {
    pub mode: String,
    pub skip: Vec<String>,
    pub require_start_print: bool,
    pub model_match: Vec<String>,
    pub nozzle_diameter: f64,
    pub max_height_mm: f64,
    pub max_bed_c: f64,
    pub max_extruder_c: f64,
    pub max_chamber_c: f64,
    pub cfs: String,
    pub allow_material_mismatch: bool,
    pub pressure_advance: BTreeMap<String, PA>,
    pub bed_mesh: bool,
    pub hook_macro: String,
    pub step_timeout_s: u64,
    pub endpoint_timeout_s: u64,
    pub observe: bool,
    pub on_problem: String,
    pub empty_head_pause: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct SafetyConfig {
    pub heaters_off_after_cancel_s: u64,
    pub idle_heater_timeout_min: u64,
    pub paused_heater_timeout_min: u64,
    pub power_loss_resume: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct FaultsConfig {
    pub history_max: usize,
    pub pause_if_not_paused: Vec<String>,
    pub pause_wait_s: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct WifiConfig {
    pub enabled: bool,
    pub iface: String,
    pub ctrl_dir: String,
    pub local_dir: String,
    pub supplicant_conf: String,
    pub start_supplicant: bool,
    pub wpa_supplicant: String,
    pub udhcpc: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct NtpConfig {
    pub manage: bool,
    pub servers: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct SystemConfig {
    pub update_script: String,
    pub update_dirs: Vec<String>,
    pub allow_local_update: bool,
    pub log_archives_keep: usize,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct SoundConfig {
    pub enabled: bool,
    pub beep_script: String,
    pub on_fault: bool,
    pub on_complete: bool,
    pub complete_tune: String,
    pub tune_shift: String,
    pub tune_tempo: f64,
    pub tune_volume: u8,
    pub on_start: bool,
    pub start_tune: String,
    pub fault_tune: String,
    pub on_load: bool,
    pub load_tune: String,
    pub unclog_tune: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct LightConfig {
    pub transport: String,
    pub ramp_ms: u64,
    pub steps_per_s: f64,
    pub gamma: f64,
    pub idle_off_min: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct CfsConfig {
    pub load_unload_enabled: bool,
    pub step_timeout_s: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct FeedDetector {
    pub enable: bool,
    pub weight: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct FeedDetectors {
    pub cfs_wheel: FeedDetector,
    pub external: FeedDetector,
    pub heater: FeedDetector,
    pub strain_gauge: FeedDetector,
    pub camera: FeedDetector,
    pub toolhead: FeedDetector,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct FeedwatchConfig {
    pub enable: bool,
    pub window_s: u64,
    pub eval_s: u64,
    pub min_commanded_mm: f64,
    pub start_grace_s: u64,
    pub warn: f64,
    pub act: f64,
    pub warn_windows: usize,
    pub act_windows: usize,
    pub smoothing: f64,
    pub score: String,
    pub min_mass: f64,
    pub low_weight: f64,
    pub action: String,
    pub warn_sound: bool,
    pub filament_diameter_mm: f64,
    pub heater_window_s: u64,
    pub heater_min_flow_mm3_s: f64,
    pub camera_valid_s: u64,
    pub external_stale_s: u64,
    pub calibration_windows: usize,
    pub detectors: FeedDetectors,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct UnclogMaterial {
    pub name: String,
    pub hot_c: f64,
    pub pull_c: f64,
    pub slow_mm_s: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct UnclogConfig {
    pub idle_off_min: u64,
    pub min_extrude_c: f64,
    pub segment_s: f64,
    pub pull_push_mm: f64,
    pub pull_speed_mm_s: f64,
    pub pull_after_clear_mm: f64,
    pub pull_max_mm: f64,
    pub slip_mm: f64,
    pub unlock_warn_c: f64,
    pub purge_mm: f64,
    pub cold_push_mm: f64,
    pub cold_pull_mm: f64,
    pub cold_pull_speed_mm_s: f64,
    pub cold_pull_move: String,
    pub cool_down_c: f64,
    pub heat_timeout_s: u64,
    pub cool_timeout_s: u64,
    pub access_x: f64,
    pub access_y: f64,
    pub access_z: f64,
    pub materials: Vec<UnclogMaterial>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct DevSockConfig {
    pub enabled: bool,
    pub bind: String,
    pub ws_port: u16,
    pub http_port: u16,
    pub lan_only: bool,
    pub require_confirm: bool,
    pub confirm_timeout_s: u64,
    pub expose_identity: bool,
    pub allow_upload: bool,
    pub allow_print_start: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct OtaConfig {
    pub enabled: bool,
    pub check_interval_hours: u64,
    pub manifest_url: String,
    pub auto_apply: bool,
    pub channel: String,
    pub ota_dir: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct LogConfig {
    pub file: String,
    pub max_bytes: u64,
    pub debug: bool,
}

impl Default for MoonrakerConfig {
    fn default() -> Self {
        Self {
            url: "ws://127.0.0.1:7125/websocket".into(),
            api_key: String::new(),
            reconnect_max_s: 30,
            call_timeout_s: 30,
        }
    }
}

impl Default for PathsConfig {
    fn default() -> Self {
        Self {
            gcodes: "/mnt/UDISK/printer_data/gcodes".into(),
            state_dir: "/mnt/UDISK/openk2/state".into(),
            log_dir: "/mnt/UDISK/openk2/logs".into(),
            printer_logs: "/mnt/UDISK/printer_data/logs".into(),
            mcu_version: "/tmp/.mcu_version".into(),
        }
    }
}

impl Default for PA {
    fn default() -> Self {
        Self {
            advance: 0.0,
            smooth_time: 0.04,
        }
    }
}

impl Default for PrintConfig {
    fn default() -> Self {
        Self {
            mode: "macro".into(),
            skip: vec![],
            require_start_print: true,
            model_match: vec!["K2".into(), "F021".into()],
            nozzle_diameter: 0.0,
            max_height_mm: 270.0,
            max_bed_c: 115.0,
            max_extruder_c: 350.0,
            max_chamber_c: 60.0,
            cfs: "auto".into(),
            allow_material_mismatch: false,
            pressure_advance: BTreeMap::new(),
            bed_mesh: false,
            hook_macro: "_K2CORE_SDCARD_PRINT_FILE".into(),
            step_timeout_s: 1800,
            endpoint_timeout_s: 10,
            observe: true,
            on_problem: "pause".into(),
            empty_head_pause: true,
        }
    }
}

impl Default for SafetyConfig {
    fn default() -> Self {
        Self {
            heaters_off_after_cancel_s: 60,
            idle_heater_timeout_min: 30,
            paused_heater_timeout_min: 60,
            power_loss_resume: false,
        }
    }
}

impl Default for FaultsConfig {
    fn default() -> Self {
        Self {
            history_max: 200,
            pause_if_not_paused: vec![],
            pause_wait_s: 10,
        }
    }
}

impl Default for WifiConfig {
    fn default() -> Self {
        Self {
            enabled: true,
            iface: "wlan0".into(),
            ctrl_dir: "/etc/wifi/wpa_supplicant/sockets".into(),
            local_dir: "/tmp".into(),
            supplicant_conf: "/etc/wifi/wpa_supplicant/wpa_supplicant.conf".into(),
            start_supplicant: false,
            wpa_supplicant: "wpa_supplicant".into(),
            udhcpc: "udhcpc".into(),
        }
    }
}

impl Default for NtpConfig {
    fn default() -> Self {
        Self {
            manage: false,
            servers: vec![
                "0.openwrt.pool.ntp.org".into(),
                "1.openwrt.pool.ntp.org".into(),
            ],
        }
    }
}

impl Default for SystemConfig {
    fn default() -> Self {
        Self {
            update_script: "/etc/ota_bin/local_ota_update.sh".into(),
            update_dirs: vec![
                "/mnt/exUDISK".into(),
                "/mnt/UDISK/openk2/update".into(),
            ],
            allow_local_update: false,
            log_archives_keep: 5,
        }
    }
}

impl Default for SoundConfig {
    fn default() -> Self {
        Self {
            enabled: true,
            beep_script: "/usr/bin/beep.sh".into(),
            on_fault: true,
            on_complete: true,
            complete_tune: "done".into(),
            tune_shift: "12".into(),
            tune_tempo: 1.05,
            tune_volume: 50,
            on_start: true,
            start_tune: "charge".into(),
            fault_tune: "wahwah".into(),
            on_load: true,
            load_tune: "caissons".into(),
            unclog_tune: "taps".into(),
        }
    }
}

impl Default for LightConfig {
    fn default() -> Self {
        Self {
            transport: "http".into(),
            ramp_ms: 800,
            steps_per_s: 25.0,
            gamma: 2.2,
            idle_off_min: 10,
        }
    }
}

impl Default for CfsConfig {
    fn default() -> Self {
        Self {
            load_unload_enabled: true,
            step_timeout_s: 300,
        }
    }
}

impl Default for FeedDetector {
    fn default() -> Self {
        Self {
            enable: true,
            weight: 0.5,
        }
    }
}

impl Default for FeedDetectors {
    fn default() -> Self {
        Self {
            cfs_wheel: FeedDetector {
                enable: true,
                weight: 0.9,
            },
            external: FeedDetector {
                enable: true,
                weight: 0.9,
            },
            heater: FeedDetector {
                enable: true,
                weight: 0.15,
            },
            strain_gauge: FeedDetector {
                enable: false,
                weight: 0.0,
            },
            camera: FeedDetector {
                enable: true,
                weight: 0.3,
            },
            toolhead: FeedDetector {
                enable: true,
                weight: 1.0,
            },
        }
    }
}

impl Default for FeedwatchConfig {
    fn default() -> Self {
        Self {
            enable: true,
            window_s: 30,
            eval_s: 5,
            min_commanded_mm: 3.0,
            start_grace_s: 60,
            warn: 0.5,
            act: 0.8,
            warn_windows: 2,
            act_windows: 3,
            smoothing: 0.5,
            score: "mean".into(),
            min_mass: 0.15,
            low_weight: 0.5,
            action: "on_problem".into(),
            warn_sound: true,
            filament_diameter_mm: 1.75,
            heater_window_s: 300,
            heater_min_flow_mm3_s: 3.0,
            camera_valid_s: 120,
            external_stale_s: 5,
            calibration_windows: 3,
            detectors: FeedDetectors::default(),
        }
    }
}

impl FeedwatchConfig {
    pub fn validate(&self) -> Result<()> {
        if !(10..=300).contains(&self.window_s) || self.eval_s < 1 || self.eval_s > self.window_s {
            bail!("feedwatch: window_s 10..300, eval_s 1..window_s");
        }
        if !(0.0..=100.0).contains(&self.min_commanded_mm) || self.start_grace_s > 3600 {
            bail!("feedwatch: min_commanded_mm 0..100, start_grace_s 0..3600");
        }
        if self.warn <= 0.0 || self.act <= 0.0 || self.warn > self.act {
            bail!("feedwatch: warn and act must be > 0 and warn <= act");
        }
        if !["mean", "sum"].contains(&self.score.as_str()) {
            bail!("feedwatch.score must be mean or sum");
        }
        if !["on_problem", "warn", "pause", "cancel"].contains(&self.action.as_str()) {
            bail!("feedwatch.action must be on_problem, warn, pause, or cancel");
        }
        Ok(())
    }
}

impl Default for UnclogMaterial {
    fn default() -> Self {
        Self {
            name: "PLA".into(),
            hot_c: 210.0,
            pull_c: 90.0,
            slow_mm_s: 2.0,
        }
    }
}

pub fn default_unclog_materials() -> Vec<UnclogMaterial> {
    vec![
        UnclogMaterial {
            name: "PLA".into(),
            hot_c: 210.0,
            pull_c: 90.0,
            slow_mm_s: 2.0,
        },
        UnclogMaterial {
            name: "PETG".into(),
            hot_c: 240.0,
            pull_c: 110.0,
            slow_mm_s: 2.0,
        },
        UnclogMaterial {
            name: "ABS/ASA".into(),
            hot_c: 250.0,
            pull_c: 130.0,
            slow_mm_s: 2.0,
        },
        UnclogMaterial {
            name: "PC".into(),
            hot_c: 270.0,
            pull_c: 150.0,
            slow_mm_s: 1.5,
        },
        UnclogMaterial {
            name: "Nylon".into(),
            hot_c: 250.0,
            pull_c: 140.0,
            slow_mm_s: 1.5,
        },
        UnclogMaterial {
            name: "TPU".into(),
            hot_c: 230.0,
            pull_c: 0.0,
            slow_mm_s: 0.8,
        },
    ]
}

pub fn validate_unclog_material(m: &UnclogMaterial, min_c: f64, max_c: f64) -> Result<()> {
    let name = m.name.trim();
    if name.is_empty() || name.len() > 16 {
        bail!("name must be 1..16 characters");
    }
    if m.hot_c < min_c || m.hot_c > max_c {
        bail!("{name}: hot_c must be {min_c:.0}..{max_c:.0}");
    }
    if m.pull_c != 0.0 && (m.pull_c < 40.0 || m.pull_c >= m.hot_c) {
        bail!("{name}: pull_c must be 0 (no cold pull) or 40..hot_c");
    }
    if !(0.5..=8.0).contains(&m.slow_mm_s) {
        bail!("{name}: slow_mm_s must be 0.5..8");
    }
    Ok(())
}

impl Default for UnclogConfig {
    fn default() -> Self {
        Self {
            idle_off_min: 15,
            min_extrude_c: 170.0,
            segment_s: 5.0,
            pull_push_mm: 5.0,
            pull_speed_mm_s: 2.0,
            pull_after_clear_mm: 30.0,
            pull_max_mm: 150.0,
            slip_mm: 60.0,
            unlock_warn_c: 50.0,
            purge_mm: 50.0,
            cold_push_mm: 10.0,
            cold_pull_mm: 50.0,
            cold_pull_speed_mm_s: 5.0,
            cold_pull_move: "force_move".into(),
            cool_down_c: 60.0,
            heat_timeout_s: 600,
            cool_timeout_s: 1200,
            access_x: 130.0,
            access_y: 10.0,
            access_z: 100.0,
            materials: default_unclog_materials(),
        }
    }
}

impl UnclogConfig {
    pub fn material(&self, name: &str) -> Option<&UnclogMaterial> {
        let want = name.trim();
        self.materials
            .iter()
            .find(|m| m.name.eq_ignore_ascii_case(want))
    }

    pub fn validate(&self, max_c: f64) -> Result<()> {
        if self.idle_off_min > 240 {
            bail!("unclog.idle_off_min must be 0..240 (0 disables)");
        }
        if !(100.0..=300.0).contains(&self.min_extrude_c) {
            bail!("unclog.min_extrude_c must be 100..300");
        }
        if !(0.5..=5.0).contains(&self.segment_s) {
            bail!("unclog.segment_s must be 0.5..5");
        }
        for (k, v) in [
            ("pull_push_mm", self.pull_push_mm),
            ("pull_after_clear_mm", self.pull_after_clear_mm),
            ("pull_max_mm", self.pull_max_mm),
            ("purge_mm", self.purge_mm),
            ("cold_push_mm", self.cold_push_mm),
            ("cold_pull_mm", self.cold_pull_mm),
            ("slip_mm", self.slip_mm),
        ] {
            if !(0.0..=150.0).contains(&v) {
                bail!("unclog.{k} must be 0..150");
            }
        }
        for (k, v) in [
            ("pull_speed_mm_s", self.pull_speed_mm_s),
            ("cold_pull_speed_mm_s", self.cold_pull_speed_mm_s),
        ] {
            if !(0.5..=8.0).contains(&v) {
                bail!("unclog.{k} must be 0.5..8");
            }
        }
        if !["force_move", "motor_off"].contains(&self.cold_pull_move.as_str()) {
            bail!("unclog.cold_pull_move must be force_move or motor_off");
        }
        if !(30.0..=150.0).contains(&self.cool_down_c)
            || self.heat_timeout_s < 30
            || self.cool_timeout_s < 30
        {
            bail!("unclog: cool_down_c 30..150, heat_timeout_s and cool_timeout_s at least 30");
        }
        if !(30.0..=150.0).contains(&self.unlock_warn_c) {
            bail!("unclog.unlock_warn_c must be 30..150");
        }
        if !(0.0..=270.0).contains(&self.access_z)
            || !(0.0..=400.0).contains(&self.access_x)
            || !(0.0..=400.0).contains(&self.access_y)
        {
            bail!("unclog: access_x/access_y 0..400, access_z 0..270");
        }
        let mut seen = HashSet::new();
        for m in &self.materials {
            validate_unclog_material(m, self.min_extrude_c, max_c)
                .with_context(|| "unclog.materials")?;
            let k = m.name.to_ascii_lowercase();
            if !seen.insert(k) {
                bail!("unclog.materials: {} twice", m.name);
            }
        }
        Ok(())
    }
}

impl Default for DevSockConfig {
    fn default() -> Self {
        Self {
            enabled: true,
            bind: "0.0.0.0".into(),
            ws_port: 9999,
            http_port: 80,
            lan_only: true,
            require_confirm: true,
            confirm_timeout_s: 60,
            expose_identity: true,
            allow_upload: true,
            allow_print_start: true,
        }
    }
}

impl Default for OtaConfig {
    fn default() -> Self {
        let base = k2_ota::OtaConfig::default();
        Self {
            enabled: base.enabled,
            check_interval_hours: base.check_interval_hours,
            manifest_url: base.manifest_url,
            auto_apply: base.auto_apply,
            channel: base.channel,
            ota_dir: base.ota_dir.to_string_lossy().to_string(),
        }
    }
}

impl Default for LogConfig {
    fn default() -> Self {
        Self {
            file: "/mnt/UDISK/openk2/logs/k2core.log".into(),
            max_bytes: 2 << 20,
            debug: false,
        }
    }
}

impl Default for Config {
    fn default() -> Self {
        Self {
            path: None,
            moonraker: MoonrakerConfig::default(),
            klippy_uds: "/tmp/klippy_uds".into(),
            paths: PathsConfig::default(),
            print: PrintConfig::default(),
            safety: SafetyConfig::default(),
            faults: FaultsConfig::default(),
            wifi: WifiConfig::default(),
            ntp: NtpConfig::default(),
            system: SystemConfig::default(),
            sound: SoundConfig::default(),
            light: LightConfig::default(),
            cfs: CfsConfig::default(),
            feedwatch: FeedwatchConfig::default(),
            unclog: UnclogConfig::default(),
            devsock: DevSockConfig::default(),
            ota: OtaConfig::default(),
            log: LogConfig::default(),
        }
    }
}

impl Config {
    pub fn to_k2_ota(&self) -> k2_ota::OtaConfig {
        k2_ota::OtaConfig {
            enabled: self.ota.enabled,
            check_interval_hours: self.ota.check_interval_hours,
            manifest_url: self.ota.manifest_url.clone(),
            auto_apply: self.ota.auto_apply,
            channel: self.ota.channel.clone(),
            ota_dir: std::path::PathBuf::from(&self.ota.ota_dir),
            state_dir: std::path::PathBuf::from(&self.paths.state_dir),
        }
    }

    pub fn load(path: &Path) -> Result<Self> {
        let mut cfg = Config::default();
        cfg.path = Some(path.to_string_lossy().to_string());
        if !path.exists() {
            return Ok(cfg);
        }
        let raw = std::fs::read_to_string(path)
            .with_context(|| format!("reading {}", path.display()))?;
        let mut loaded: Config =
            serde_json::from_str(&raw).with_context(|| format!("parsing {}", path.display()))?;
        loaded.path = Some(path.to_string_lossy().to_string());
        loaded
            .validate()
            .with_context(|| format!("validating {}", path.display()))?;
        Ok(loaded)
    }

    pub fn validate(&mut self) -> Result<()> {
        if !["macro", "stock"].contains(&self.print.mode.as_str()) {
            bail!("print.mode must be macro or stock, got {:?}", self.print.mode);
        }
        if !["auto", "on", "off"].contains(&self.print.cfs.as_str()) {
            bail!(
                "print.cfs must be auto, on or off, got {:?}",
                self.print.cfs
            );
        }
        if !["warn", "pause", "cancel"].contains(&self.print.on_problem.as_str()) {
            bail!(
                "print.on_problem must be warn, pause or cancel, got {:?}",
                self.print.on_problem
            );
        }
        if self.print.step_timeout_s == 0 {
            bail!("print.step_timeout_s must be > 0");
        }
        if self.print.hook_macro.is_empty()
            || self
                .print
                .hook_macro
                .chars()
                .any(|c| c == ' ' || c == '\n' || c == '\'' || c == '"')
        {
            bail!("print.hook_macro must be one word");
        }
        if self.light.ramp_ms > 10000
            || !(1.0..=50.0).contains(&self.light.steps_per_s)
            || !(1.0..=4.0).contains(&self.light.gamma)
        {
            bail!("light: ramp_ms 0..10000, steps_per_s 1..50, gamma 1..4");
        }
        if self.light.idle_off_min > 1440 {
            bail!("light.idle_off_min must be 0..1440 (0 disables)");
        }
        if !(1..=120).contains(&self.print.endpoint_timeout_s) {
            bail!("print.endpoint_timeout_s must be 1..120");
        }
        if !["http", "ws"].contains(&self.light.transport.as_str()) {
            bail!("light.transport must be http or ws");
        }
        if !(30..=1800).contains(&self.cfs.step_timeout_s) {
            bail!("cfs.step_timeout_s must be 30..1800");
        }
        self.feedwatch.validate()?;
        self.unclog.validate(self.print.max_extruder_c)?;
        if self.moonraker.call_timeout_s == 0 {
            self.moonraker.call_timeout_s = 30;
        }
        if self.moonraker.reconnect_max_s == 0 {
            self.moonraker.reconnect_max_s = 30;
        }
        Ok(())
    }

    pub fn redacted(&self) -> Self {
        let mut copy = self.clone();
        if !copy.moonraker.api_key.is_empty() {
            copy.moonraker.api_key = "<set>".into();
        }
        copy
    }

    pub fn patch(path: &Path, section: &str, values: &HashMap<String, Value>) -> Result<()> {
        let mut root: Map<String, Value> = if path.exists() {
            let text = std::fs::read_to_string(path)?;
            serde_json::from_str(&text)?
        } else {
            Map::new()
        };
        let sec = root
            .entry(section.to_string())
            .or_insert_with(|| Value::Object(Map::new()));
        if !sec.is_object() {
            *sec = Value::Object(Map::new());
        }
        let sec_obj = sec.as_object_mut().expect("object inserted above");
        for (k, v) in values {
            sec_obj.insert(k.clone(), v.clone());
        }
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent)?;
        }
        let tmp = path.with_extension("json.tmp");
        let mut serialized = serde_json::to_string_pretty(&root)?;
        serialized.push('\n');
        std::fs::write(&tmp, serialized)?;
        std::fs::rename(&tmp, path)?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn default_config_validates_and_redacts() {
        let mut cfg = Config::default();
        cfg.moonraker.api_key = "secret".into();
        assert!(cfg.validate().is_ok());
        assert_eq!(cfg.redacted().moonraker.api_key, "<set>");
    }

    #[test]
    fn patch_preserves_other_keys_atomically() {
        let dir = std::env::temp_dir().join(format!("k2core_cfg_{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let path = dir.join("core.json");

        let mut sound = HashMap::new();
        sound.insert("tune_volume".into(), Value::from(25));
        Config::patch(&path, "sound", &sound).unwrap();

        let mut ota = HashMap::new();
        ota.insert("auto_apply".into(), Value::from(true));
        Config::patch(&path, "ota", &ota).unwrap();

        let loaded = Config::load(&path).unwrap();
        assert_eq!(loaded.sound.tune_volume, 25);
        assert!(loaded.ota.auto_apply);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
