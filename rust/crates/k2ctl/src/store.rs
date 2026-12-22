use std::collections::{HashMap, VecDeque};
use std::path::{Path, PathBuf};
use std::sync::{Arc, RwLock};

use anyhow::{Context, Result};
use chrono::Utc;
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct CFSRule {
    pub ok: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reason: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct DryRec {
    pub temp_c: i32,
    pub hours: i32,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ProfileFanRec {
    pub part_min: i32,
    pub part_max: i32,
    pub aux: i32,
    pub exhaust: i32,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct Profile {
    #[serde(default)]
    pub id: String,
    pub vendor: String,
    pub name: String,
    #[serde(rename = "type")]
    pub material_type: String,
    pub min_temp: i32,
    pub max_temp: i32,
    pub pressure: f64,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub rfid: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub color: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub colors: Vec<String>,
    #[serde(default, skip_serializing_if = "is_zero_f64")]
    pub density: f64,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub notes: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub slicer_preset: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub fans: Option<ProfileFanRec>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub cfs: Option<CFSRule>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub warnings: Vec<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dry: Option<DryRec>,
}

fn is_zero_f64(v: &f64) -> bool {
    *v == 0.0
}

impl Profile {
    pub fn flexible(&self) -> bool {
        let upper = format!("{} {}", self.material_type, self.name).to_uppercase();
        ["TPU", "TPE", "TPC", "FLEX", "SOFT", "ELASTIC", "RUBBER"]
            .iter()
            .any(|kw| upper.contains(kw))
    }

    pub fn cfs_ok(&self) -> (bool, String) {
        if self.flexible() {
            return (
                false,
                "flexible filament bends and binds in the CFS tubes and hub; the K2 CFS does not support it. Load it on the external spool holder".to_string(),
            );
        }
        if let Some(rule) = &self.cfs {
            return (rule.ok, rule.reason.clone());
        }
        (true, String::new())
    }

    pub fn recommended(&self) -> (i32, i32, i32) {
        if let Some(fans) = &self.fans {
            if fans.part_max > 0 || fans.aux > 0 || fans.exhaust > 0 {
                return (
                    fans.part_max.clamp(0, 100),
                    fans.aux.clamp(0, 100),
                    fans.exhaust.clamp(0, 100),
                );
            }
        }
        recommended_fans(&self.material_type)
    }
}

pub fn recommended_fans(material: &str) -> (i32, i32, i32) {
    let m = material.trim().to_uppercase();
    if m.is_empty() {
        return (50, 0, 0);
    }
    if m.starts_with("PLA") {
        return (100, 70, 0);
    }
    if m.starts_with("PETG") || m.starts_with("PET") || m.starts_with("PCTG") {
        return (60, 40, 0);
    }
    if m.starts_with("ABS") || m.starts_with("ASA") || m.starts_with("HIPS") {
        return (20, 0, 0);
    }
    if m.starts_with("PC")
        || m.starts_with("PA")
        || m.starts_with("PPA")
        || m.starts_with("PPS")
        || m.starts_with("NYLON")
    {
        return (15, 0, 0);
    }
    if m.starts_with("TPU") || m.starts_with("TPE") {
        return (100, 50, 0);
    }
    (50, 0, 0)
}

pub fn slug(s: &str) -> String {
    let mut out = String::new();
    let mut last = '-';
    for ch in s.to_lowercase().chars() {
        if ch.is_ascii_lowercase() || ch.is_ascii_digit() {
            out.push(ch);
            last = ch;
        } else if ch == '+' {
            out.push_str("plus");
            last = 's';
        } else if last != '-' {
            out.push('-');
            last = '-';
        }
    }
    out.trim_matches('-').to_string()
}

pub struct Catalog {
    path: PathBuf,
    list: RwLock<Vec<Profile>>,
}

impl Catalog {
    pub fn load(path: impl AsRef<Path>) -> Result<Arc<Self>> {
        let path = path.as_ref().to_path_buf();
        let list = if path.exists() {
            let bytes = std::fs::read(&path)
                .with_context(|| format!("read profiles catalog {}", path.display()))?;
            let mut items: Vec<Profile> = serde_json::from_slice(&bytes)
                .with_context(|| format!("parse profiles catalog {}", path.display()))?;
            normalize_profiles(&mut items);
            items
        } else {
            Vec::new()
        };
        Ok(Arc::new(Self {
            path,
            list: RwLock::new(list),
        }))
    }

    pub fn all(&self) -> Vec<Profile> {
        self.list.read().unwrap().clone()
    }

    pub fn get(&self, id: &str) -> Option<Profile> {
        self.list
            .read()
            .unwrap()
            .iter()
            .find(|p| p.id == id)
            .cloned()
    }

    pub fn find(&self, vendor: &str, name: &str) -> Option<Profile> {
        self.list
            .read()
            .unwrap()
            .iter()
            .find(|p| p.vendor.eq_ignore_ascii_case(vendor) && p.name.eq_ignore_ascii_case(name))
            .cloned()
    }

    pub fn upsert(&self, mut profile: Profile) -> Result<Profile> {
        if profile.id.trim().is_empty() {
            profile.id = slug(&format!("{} {}", profile.vendor, profile.name));
        }
        let saved = profile.clone();
        let mut g = self.list.write().unwrap();
        if let Some(existing) = g.iter_mut().find(|p| p.id == profile.id) {
            *existing = profile;
        } else {
            g.push(profile);
        }
        normalize_profiles(&mut g);
        write_json_atomic(&self.path, &*g)?;
        Ok(saved)
    }

    pub fn delete(&self, id: &str) -> Result<bool> {
        let mut g = self.list.write().unwrap();
        let before = g.len();
        g.retain(|p| p.id != id);
        let removed = g.len() != before;
        if removed {
            write_json_atomic(&self.path, &*g)?;
        }
        Ok(removed)
    }

    pub fn reload(&self) -> Result<usize> {
        let list = if self.path.exists() {
            let bytes = std::fs::read(&self.path)
                .with_context(|| format!("read profiles catalog {}", self.path.display()))?;
            let mut items: Vec<Profile> = serde_json::from_slice(&bytes)
                .with_context(|| format!("parse profiles catalog {}", self.path.display()))?;
            normalize_profiles(&mut items);
            items
        } else {
            Vec::new()
        };
        let n = list.len();
        *self.list.write().unwrap() = list;
        Ok(n)
    }
}

fn normalize_profiles(list: &mut [Profile]) {
    for p in list.iter_mut() {
        if p.id.trim().is_empty() {
            p.id = slug(&format!("{} {}", p.vendor, p.name));
        }
    }
    list.sort_by(|a, b| a.vendor.cmp(&b.vendor).then_with(|| a.name.cmp(&b.name)));
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct BayOverride {
    #[serde(default, rename = "box")]
    pub box_id: i32,
    #[serde(default)]
    pub slot: i32,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub profile: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub colors: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub notes: String,
}

pub struct BayStore {
    path: PathBuf,
    map: RwLock<HashMap<String, BayOverride>>,
}

impl BayStore {
    pub fn load(path: impl AsRef<Path>) -> Result<Arc<Self>> {
        let path = path.as_ref().to_path_buf();
        let mut map: HashMap<String, BayOverride> = HashMap::new();
        if path.exists() {
            let bytes = std::fs::read(&path)
                .with_context(|| format!("read bay overrides {}", path.display()))?;
            if let Ok(raw) = serde_json::from_slice::<HashMap<String, BayOverride>>(&bytes) {
                for (k, mut v) in raw {
                    if let Some((b_str, s_str)) = k.split_once('/') {
                        // Legacy Go format: "0/0" = external rack, "1/s".."4/s" = CFS 1..4.
                        // Rust format uses "4:0" for external rack and "0:s".."3:s" for CFS 1..4.
                        if let (Ok(gb), Ok(gs)) = (b_str.parse::<i32>(), s_str.parse::<i32>()) {
                            let rb = if gb == 0 { 4 } else { gb - 1 };
                            v.box_id = rb;
                            v.slot = gs;
                            map.entry(format!("{rb}:{gs}")).or_insert(v);
                            continue;
                        }
                    }
                    map.insert(k, v);
                }
            }
        }
        Ok(Arc::new(Self {
            path,
            map: RwLock::new(map),
        }))
    }

    pub fn get(&self, box_id: i32, slot: i32) -> Option<BayOverride> {
        let g = self.map.read().unwrap();
        g.get(&format!("{box_id}:{slot}"))
            .or_else(|| {
                let gb = if box_id == 4 { 0 } else { box_id + 1 };
                g.get(&format!("{gb}/{slot}"))
            })
            .cloned()
    }

    pub fn set(&self, entry: BayOverride) -> Result<()> {
        let mut g = self.map.write().unwrap();
        let key = format!("{}:{}", entry.box_id, entry.slot);
        if entry.profile.is_empty() && entry.colors.is_empty() && entry.notes.is_empty() {
            g.remove(&key);
        } else {
            g.insert(key, entry);
        }
        write_json_atomic(&self.path, &*g)
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct CostSettings {
    pub currency: String,
    pub kwh_price: f64,
    pub hotend_w: f64,
    pub bed_w: f64,
    pub base_w: f64,
    pub ambient_c: f64,
    pub default_kg: f64,
    #[serde(default)]
    pub price_per_kg: HashMap<String, f64>,
}

impl Default for CostSettings {
    fn default() -> Self {
        let mut price_per_kg = HashMap::new();
        for (mat, price) in [
            ("PLA", 18.0),
            ("PETG", 20.0),
            ("ABS", 22.0),
            ("ASA", 26.0),
            ("TPU", 30.0),
            ("PA", 45.0),
            ("PC", 40.0),
        ] {
            price_per_kg.insert(mat.to_string(), price);
        }
        Self {
            currency: "USD".to_string(),
            kwh_price: 0.15,
            hotend_w: 60.0,
            bed_w: 1000.0,
            base_w: 45.0,
            ambient_c: 25.0,
            default_kg: 20.0,
            price_per_kg,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Default)]
pub struct JobMeter {
    pub secs: i64,
    pub bed_duty_s: f64,
    pub hot_duty_s: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct JobMaterial {
    #[serde(rename = "type")]
    pub material_type: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub color: String,
    pub density: f64,
    pub mm: f64,
    pub g: f64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub gcode_price_kg: Option<f64>,
    pub price_kg: f64,
    pub cost: f64,
    pub source: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct JobRecord {
    pub id: String,
    pub file: String,
    pub title: String,
    pub status: String,
    pub start: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub end: Option<i64>,
    pub total_s: i64,
    pub print_s: i64,
    pub filament_mm: f64,
    pub bed_c: f64,
    pub nozzle_c: f64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub slicer_s: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub height_mm: Option<f64>,
    pub thumb: bool,
    pub exists: bool,
    #[serde(default)]
    pub materials: Vec<JobMaterial>,
    #[serde(default)]
    pub meter: JobMeter,
    pub g: f64,
    pub kwh: f64,
    pub filament_cost: f64,
    pub energy_cost: f64,
    pub cost: f64,
    pub measured_pct: i32,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Default)]
pub struct JobTotals {
    pub jobs: usize,
    pub g: f64,
    pub kwh: f64,
    pub filament_cost: f64,
    pub energy_cost: f64,
    pub cost: f64,
    pub hours: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct JobLedger {
    pub settings: CostSettings,
    pub totals: JobTotals,
    pub jobs: Vec<JobRecord>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
struct PersistedLedger {
    #[serde(default)]
    settings: CostSettings,
    #[serde(default)]
    jobs: Vec<JobRecord>,
}

pub struct JobStore {
    path: PathBuf,
    inner: RwLock<PersistedLedger>,
}

fn parse_jobs_json(bytes: &[u8]) -> PersistedLedger {
    if let Ok(p) = serde_json::from_slice::<PersistedLedger>(bytes) {
        return p;
    }
    let Ok(val) = serde_json::from_slice::<serde_json::Value>(bytes) else {
        return PersistedLedger::default();
    };
    let settings = val
        .get("settings")
        .and_then(|s| serde_json::from_value::<CostSettings>(s.clone()).ok())
        .unwrap_or_default();
    let mut jobs = Vec::new();
    let as_i64 = |v: Option<&serde_json::Value>| -> i64 {
        v.and_then(|x| x.as_i64().or_else(|| x.as_f64().map(|f| f.round() as i64)))
            .unwrap_or(0)
    };
    let as_opt_i64 = |v: Option<&serde_json::Value>| -> Option<i64> {
        v.and_then(|x| x.as_i64().or_else(|| x.as_f64().map(|f| f.round() as i64)))
    };
    let parse_one = |id_fallback: &str, obj: &serde_json::Value| -> Option<JobRecord> {
        let file = obj.get("file")?.as_str()?.to_string();
        let id = obj
            .get("id")
            .and_then(|v| v.as_str())
            .filter(|s| !s.is_empty())
            .unwrap_or(id_fallback)
            .to_string();
        let title = obj
            .get("title")
            .and_then(|v| v.as_str())
            .unwrap_or(&file)
            .to_string();
        let status = obj
            .get("status")
            .and_then(|v| v.as_str())
            .unwrap_or("completed")
            .to_string();
        let meter_obj = obj.get("meter");
        let meter = JobMeter {
            secs: as_i64(meter_obj.and_then(|m| m.get("secs"))),
            bed_duty_s: meter_obj
                .and_then(|m| m.get("bed_duty_s"))
                .and_then(|v| v.as_f64())
                .unwrap_or(0.0),
            hot_duty_s: meter_obj
                .and_then(|m| m.get("hot_duty_s"))
                .and_then(|v| v.as_f64())
                .unwrap_or(0.0),
        };
        let materials = obj
            .get("materials")
            .and_then(|m| serde_json::from_value::<Vec<JobMaterial>>(m.clone()).ok())
            .unwrap_or_default();
        Some(JobRecord {
            id,
            file,
            title,
            status,
            start: as_i64(obj.get("start")),
            end: as_opt_i64(obj.get("end")),
            total_s: as_i64(obj.get("total_s")),
            print_s: as_i64(obj.get("print_s")),
            filament_mm: obj
                .get("filament_mm")
                .and_then(|v| v.as_f64())
                .unwrap_or(0.0),
            bed_c: obj.get("bed_c").and_then(|v| v.as_f64()).unwrap_or(0.0),
            nozzle_c: obj.get("nozzle_c").and_then(|v| v.as_f64()).unwrap_or(0.0),
            slicer_s: as_opt_i64(obj.get("slicer_s")),
            height_mm: obj.get("height_mm").and_then(|v| v.as_f64()),
            thumb: obj
                .get("thumb")
                .or_else(|| obj.get("has_thumb"))
                .and_then(|v| v.as_bool())
                .unwrap_or(false),
            exists: obj.get("exists").and_then(|v| v.as_bool()).unwrap_or(true),
            materials,
            meter,
            g: obj.get("g").and_then(|v| v.as_f64()).unwrap_or(0.0),
            kwh: obj.get("kwh").and_then(|v| v.as_f64()).unwrap_or(0.0),
            filament_cost: obj
                .get("filament_cost")
                .and_then(|v| v.as_f64())
                .unwrap_or(0.0),
            energy_cost: obj
                .get("energy_cost")
                .and_then(|v| v.as_f64())
                .unwrap_or(0.0),
            cost: obj.get("cost").and_then(|v| v.as_f64()).unwrap_or(0.0),
            measured_pct: as_i64(obj.get("measured_pct")) as i32,
        })
    };
    match val.get("jobs") {
        Some(serde_json::Value::Array(arr)) => {
            for item in arr {
                if let Some(j) = parse_one("", item) {
                    jobs.push(j);
                }
            }
        }
        Some(serde_json::Value::Object(map)) => {
            for (k, item) in map {
                if let Some(j) = parse_one(k, item) {
                    jobs.push(j);
                }
            }
        }
        _ => {}
    }
    jobs.sort_by(|a, b| b.start.cmp(&a.start));
    PersistedLedger { settings, jobs }
}

impl JobStore {
    pub fn load(path: impl AsRef<Path>) -> Result<Arc<Self>> {
        let path = path.as_ref().to_path_buf();
        let data = if path.exists() {
            let bytes = std::fs::read(&path)
                .with_context(|| format!("read job ledger {}", path.display()))?;
            parse_jobs_json(&bytes)
        } else {
            PersistedLedger::default()
        };
        Ok(Arc::new(Self {
            path,
            inner: RwLock::new(data),
        }))
    }

    pub fn snapshot(&self) -> JobLedger {
        let g = self.inner.read().unwrap();
        let mut totals = JobTotals {
            jobs: g.jobs.len(),
            ..Default::default()
        };
        for j in &g.jobs {
            totals.g += j.g;
            totals.kwh += j.kwh;
            totals.filament_cost += j.filament_cost;
            totals.energy_cost += j.energy_cost;
            totals.cost += j.cost;
            totals.hours += (j.print_s as f64) / 3600.0;
        }
        JobLedger {
            settings: g.settings.clone(),
            totals,
            jobs: g.jobs.clone(),
        }
    }

    pub fn update_settings(&self, patch: serde_json::Value) -> Result<CostSettings> {
        let mut g = self.inner.write().unwrap();
        if let Some(cur) = patch.get("currency").and_then(|v| v.as_str()) {
            let cur = cur.trim();
            if !cur.is_empty() {
                g.settings.currency = cur.to_string();
            }
        }
        if let Some(v) = patch.get("kwh_price").and_then(|v| v.as_f64()) {
            if v >= 0.0 {
                g.settings.kwh_price = v;
            }
        }
        if let Some(v) = patch.get("hotend_w").and_then(|v| v.as_f64()) {
            if v >= 0.0 {
                g.settings.hotend_w = v;
            }
        }
        if let Some(v) = patch.get("bed_w").and_then(|v| v.as_f64()) {
            if v >= 0.0 {
                g.settings.bed_w = v;
            }
        }
        if let Some(v) = patch.get("base_w").and_then(|v| v.as_f64()) {
            if v >= 0.0 {
                g.settings.base_w = v;
            }
        }
        if let Some(v) = patch.get("ambient_c").and_then(|v| v.as_f64()) {
            g.settings.ambient_c = v;
        }
        if let Some(v) = patch.get("default_kg").and_then(|v| v.as_f64()) {
            if v >= 0.0 {
                g.settings.default_kg = v;
            }
        }
        if let Some(obj) = patch.get("price_per_kg").and_then(|v| v.as_object()) {
            for (k, val) in obj {
                if let Some(price) = val.as_f64() {
                    if price >= 0.0 {
                        g.settings.price_per_kg.insert(k.to_uppercase(), price);
                    }
                }
            }
        }
        let saved = g.settings.clone();
        write_json_atomic(&self.path, &*g)?;
        Ok(saved)
    }

    pub fn record_tick(&self, file: &str, state: &str, elapsed_s: f64, filament_mm: f64, bed_c: f64, nozzle_c: f64) {
        if file.trim().is_empty() {
            return;
        }
        let normalized = state.trim().to_ascii_lowercase();
        let active = matches!(normalized.as_str(), "printing" | "paused");
        let terminal = matches!(normalized.as_str(), "complete" | "cancelled" | "error");
        if !active && !terminal {
            return;
        }
        let mut g = self.inner.write().unwrap();
        let settings = g.settings.clone();
        let now = Utc::now().timestamp();
        let idx = g.jobs.iter().position(|j| j.file == file && j.end.is_none());
        if active && idx.is_none() {
            let title = file.rsplit('/').next().unwrap_or(file).to_string();
            g.jobs.insert(
                0,
                JobRecord {
                    id: format!("{now}"),
                    file: file.to_string(),
                    title,
                    status: normalized.clone(),
                    start: now,
                    end: None,
                    total_s: elapsed_s as i64,
                    print_s: elapsed_s as i64,
                    filament_mm,
                    bed_c,
                    nozzle_c,
                    slicer_s: None,
                    height_mm: None,
                    thumb: false,
                    exists: true,
                    materials: Vec::new(),
                    meter: JobMeter::default(),
                    g: (filament_mm * 0.00298),
                    kwh: 0.0,
                    filament_cost: 0.0,
                    energy_cost: 0.0,
                    cost: 0.0,
                    measured_pct: 0,
                },
            );
            let _ = write_json_atomic(&self.path, &*g);
            return;
        }
        if let Some(i) = idx {
            let j = &mut g.jobs[i];
            j.status = normalized.clone();
            j.print_s = elapsed_s.max(j.print_s as f64) as i64;
            j.total_s = (now - j.start).max(j.print_s);
            j.filament_mm = filament_mm.max(j.filament_mm);
            j.bed_c = bed_c.max(j.bed_c);
            j.nozzle_c = nozzle_c.max(j.nozzle_c);
            j.g = j.filament_mm * 0.00298;
            j.filament_cost = (j.g / 1000.0) * settings.default_kg;
            j.meter.secs += 1;
            let avg_w = settings.base_w
                + if bed_c > 30.0 { settings.bed_w * 0.35 } else { 0.0 }
                + if nozzle_c > 60.0 { settings.hotend_w * 0.7 } else { 0.0 };
            j.kwh = ((j.print_s as f64) / 3600.0) * (avg_w / 1000.0);
            j.energy_cost = j.kwh * settings.kwh_price;
            j.cost = j.filament_cost + j.energy_cost;
            if terminal {
                j.end = Some(now);
            }
            if terminal || j.meter.secs % 30 == 0 {
                let _ = write_json_atomic(&self.path, &*g);
            }
        }
    }

    pub fn thumb_path(&self, id: &str) -> Option<PathBuf> {
        if id.is_empty()
            || id.contains('/')
            || id.contains('\\')
            || id.contains("..")
            || !id
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
        {
            return None;
        }
        let parent = self.path.parent()?;
        for dir in ["thumbs", "job_thumbs"] {
            for ext in ["png", "jpg"] {
                let cand = parent.join(dir).join(format!("{id}.{ext}"));
                if cand.is_file() {
                    return Some(cand);
                }
            }
        }
        None
    }

    pub fn estimate(&self, name: &str, head: &str, tail: &str) -> serde_json::Value {
        let (settings, factor, factor_jobs) = {
            let g = self.inner.read().unwrap();
            let mut ratios = Vec::new();
            for j in &g.jobs {
                if (j.status == "completed" || j.status == "complete")
                    && j.slicer_s.unwrap_or(0) > 300
                    && j.total_s > 0
                {
                    let r = j.total_s as f64 / j.slicer_s.unwrap() as f64;
                    if (0.7..2.5).contains(&r) {
                        ratios.push(r);
                    }
                }
            }
            let (f, n) = if ratios.len() < 3 {
                (1.08, ratios.len())
            } else {
                ratios.sort_by(|a, b| a.partial_cmp(b).unwrap_or(std::cmp::Ordering::Equal));
                (ratios[ratios.len() / 2], ratios.len())
            };
            (g.settings.clone(), f, n)
        };

        let mut grams = 0.0f64;
        let mut mm = 0.0f64;
        let mut slicer_s = 0.0f64;
        let mut bed_c = 0.0f64;
        let mut nozzle_c = 0.0f64;
        let mut mat_type = String::new();
        let mut mat_source = String::new();

        for text in [head, tail] {
            for raw in text.lines() {
                let line = raw.trim();
                let Some(body) = line.strip_prefix(';').map(str::trim) else {
                    continue;
                };
                let Some((k, v)) = body.split_once('=') else {
                    continue;
                };
                let key = k.trim().to_ascii_lowercase();
                let val = v.trim();
                match key.as_str() {
                    "filament used [g]" | "total filament used [g]" => {
                        let sum: f64 = val
                            .split(',')
                            .filter_map(|p| p.trim().parse::<f64>().ok())
                            .sum();
                        if sum > 0.0 && grams == 0.0 {
                            grams = sum;
                        }
                    }
                    "filament used [mm]" => {
                        let sum: f64 = val
                            .split(',')
                            .filter_map(|p| p.trim().parse::<f64>().ok())
                            .sum();
                        if sum > 0.0 && mm == 0.0 {
                            mm = sum;
                        }
                    }
                    "filament_type" => {
                        if mat_type.is_empty() {
                            if let Some(first) = val.split([';', ',']).next() {
                                let t = first.trim().trim_matches('"').to_ascii_uppercase();
                                if !t.is_empty() {
                                    mat_type = t;
                                    mat_source = "gcode".into();
                                }
                            }
                        }
                    }
                    "estimated printing time (normal mode)"
                    | "estimated printing time (silent mode)" => {
                        if slicer_s == 0.0 {
                            slicer_s = parse_slicer_duration(val);
                        }
                    }
                    "bed_temperature"
                    | "first_layer_bed_temperature"
                    | "hot_plate_temp"
                    | "textured_plate_temp" => {
                        if bed_c == 0.0 {
                            if let Some(first) = val.split([',', ';']).next() {
                                if let Ok(t) = first.trim().parse::<f64>() {
                                    if t > 0.0 {
                                        bed_c = t;
                                    }
                                }
                            }
                        }
                    }
                    "nozzle_temperature" | "first_layer_temperature" | "temperature" => {
                        if nozzle_c == 0.0 {
                            if let Some(first) = val.split([',', ';']).next() {
                                if let Ok(t) = first.trim().parse::<f64>() {
                                    if t > 0.0 {
                                        nozzle_c = t;
                                    }
                                }
                            }
                        }
                    }
                    _ => {}
                }
            }
        }

        if grams == 0.0 && mm > 0.0 {
            grams = mm * 0.00298;
        }
        if mat_type.is_empty() {
            let upper_name = name.to_ascii_uppercase();
            for cand in ["PETG", "ABS", "ASA", "TPU", "PA", "PC", "PLA"] {
                if upper_name.contains(cand) {
                    mat_type = cand.into();
                    mat_source = "filename".into();
                    break;
                }
            }
            if mat_type.is_empty() {
                mat_type = "PLA".into();
                mat_source = "default".into();
            }
        }
        let price_kg = settings
            .price_per_kg
            .get(&mat_type)
            .copied()
            .unwrap_or(settings.default_kg);
        let filament_cost = (grams / 1000.0) * price_kg;
        let total_s = slicer_s * factor;
        let avg_w = settings.base_w
            + if bed_c > 30.0 {
                settings.bed_w * 0.35
            } else {
                0.0
            }
            + if nozzle_c > 60.0 {
                settings.hotend_w * 0.7
            } else {
                0.0
            };
        let kwh = (total_s / 3600.0) * (avg_w / 1000.0);
        let energy_cost = kwh * settings.kwh_price;
        let cost = filament_cost + energy_cost;

        let mut warnings = Vec::new();
        if grams == 0.0 && mm == 0.0 {
            warnings.push("no filament lengths in the file; is it sliced gcode?".to_string());
        }
        if slicer_s == 0.0 {
            warnings.push("no slicer time in the file, so no electricity estimate".to_string());
        }
        if mat_source != "gcode" {
            warnings.push(format!(
                "material type {mat_type} guessed from the {mat_source}"
            ));
        }

        let title = name
            .rsplit('/')
            .next()
            .unwrap_or(name)
            .strip_suffix(".gcode")
            .or_else(|| name.rsplit('/').next().unwrap_or(name).strip_suffix(".gco"))
            .unwrap_or_else(|| name.rsplit('/').next().unwrap_or(name))
            .replace('_', " ");

        let density = match mat_type.as_str() {
            "PETG" => 1.27,
            "ABS" => 1.04,
            "ASA" => 1.07,
            "TPU" => 1.21,
            "PA" => 1.14,
            "PC" => 1.20,
            _ => 1.24,
        };
        let materials = if grams > 0.0 || mm > 0.0 {
            vec![JobMaterial {
                material_type: mat_type,
                name: String::new(),
                color: String::new(),
                density,
                mm,
                g: grams,
                gcode_price_kg: None,
                price_kg,
                cost: filament_cost,
                source: mat_source,
            }]
        } else {
            Vec::new()
        };

        serde_json::json!({
            "name": name,
            "title": title,
            "materials": materials,
            "g": grams,
            "filament_cost": filament_cost,
            "slicer_s": slicer_s,
            "total_s": total_s,
            "time_factor": factor,
            "factor_jobs": factor_jobs,
            "kwh": kwh,
            "energy_cost": energy_cost,
            "cost": cost,
            "bed_c": bed_c,
            "nozzle_c": nozzle_c,
            "currency": settings.currency,
            "warnings": warnings,
        })
    }
}

fn parse_slicer_duration(s: &str) -> f64 {
    let mut total = 0.0;
    for tok in s.split_whitespace() {
        let lower = tok.to_ascii_lowercase();
        if let Some(v) = lower.strip_suffix('d') {
            total += v.parse::<f64>().unwrap_or(0.0) * 86400.0;
        } else if let Some(v) = lower.strip_suffix('h') {
            total += v.parse::<f64>().unwrap_or(0.0) * 3600.0;
        } else if let Some(v) = lower.strip_suffix('m') {
            total += v.parse::<f64>().unwrap_or(0.0) * 60.0;
        } else if let Some(v) = lower.strip_suffix('s') {
            total += v.parse::<f64>().unwrap_or(0.0);
        }
    }
    total
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Default)]
pub struct ShareSent {
    pub status: u64,
    pub camera: u64,
    pub lapse: u64,
    pub path: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ShareState {
    pub enabled: bool,
    pub relay_host: String,
    pub channel_id: String,
    pub has_key: bool,
    pub pubkey: String,
    pub include_camera: bool,
    pub include_lapse: bool,
    pub include_model: bool,
    pub status_interval_s: i32,
    pub camera_interval_s: i32,
    pub running: bool,
    pub transport: String,
    pub last_publish: String,
    pub last_ack: String,
    pub last_error: String,
    pub seq: u64,
    pub lost: u64,
    pub job: u64,
    pub sent: ShareSent,
}

impl Default for ShareState {
    fn default() -> Self {
        Self {
            enabled: false,
            relay_host: String::new(),
            channel_id: String::new(),
            has_key: false,
            pubkey: String::new(),
            include_camera: true,
            include_lapse: false,
            include_model: true,
            status_interval_s: 5,
            camera_interval_s: 30,
            running: false,
            transport: String::new(),
            last_publish: String::new(),
            last_ack: String::new(),
            last_error: String::new(),
            seq: 0,
            lost: 0,
            job: 0,
            sent: ShareSent::default(),
        }
    }
}

pub struct ShareStore {
    path: PathBuf,
    inner: RwLock<ShareState>,
}

impl ShareStore {
    pub fn load(path: impl AsRef<Path>) -> Result<Arc<Self>> {
        let path = path.as_ref().to_path_buf();
        let state = if path.exists() {
            let bytes = std::fs::read(&path)
                .with_context(|| format!("read share config {}", path.display()))?;
            serde_json::from_slice(&bytes).unwrap_or_default()
        } else {
            ShareState::default()
        };
        Ok(Arc::new(Self {
            path,
            inner: RwLock::new(state),
        }))
    }

    pub fn snapshot(&self) -> ShareState {
        self.inner.read().unwrap().clone()
    }

    pub fn patch(&self, body: &serde_json::Value) -> Result<ShareState> {
        let mut g = self.inner.write().unwrap();
        if let Some(v) = body.get("enabled").and_then(|v| v.as_bool()) {
            g.enabled = v;
        }
        if let Some(v) = body.get("include_camera").and_then(|v| v.as_bool()) {
            g.include_camera = v;
        }
        if let Some(v) = body.get("include_lapse").and_then(|v| v.as_bool()) {
            g.include_lapse = v;
        }
        if let Some(v) = body.get("include_model").and_then(|v| v.as_bool()) {
            g.include_model = v;
        }
        if let Some(v) = body.get("status_interval_s").and_then(|v| v.as_i64()) {
            g.status_interval_s = v.clamp(1, 300) as i32;
        }
        if let Some(v) = body.get("camera_interval_s").and_then(|v| v.as_i64()) {
            g.camera_interval_s = v.clamp(5, 3600) as i32;
        }
        let saved = g.clone();
        write_json_atomic(&self.path, &*g)?;
        Ok(saved)
    }

    pub fn link(&self, raw_link: &str) -> Result<ShareState> {
        let trimmed = raw_link.trim();
        anyhow::ensure!(!trimmed.is_empty(), "link is required");
        let mut relay_host = String::new();
        let channel_id;
        if let Some(rest) = trimmed
            .strip_prefix("https://")
            .or_else(|| trimmed.strip_prefix("http://"))
            .or_else(|| trimmed.strip_prefix("openk2://"))
        {
            let parts: Vec<&str> = rest.split('/').collect();
            relay_host = parts.first().copied().unwrap_or_default().to_string();
            channel_id = parts
                .iter()
                .rev()
                .find(|s| !s.is_empty())
                .copied()
                .unwrap_or_default()
                .to_string();
        } else if let Some((h, c)) = trimmed.split_once('/') {
            relay_host = h.to_string();
            channel_id = c.to_string();
        } else {
            channel_id = trimmed.to_string();
        }
        let mut g = self.inner.write().unwrap();
        g.relay_host = relay_host;
        g.channel_id = channel_id;
        g.has_key = true;
        g.enabled = true;
        g.last_error.clear();
        let saved = g.clone();
        write_json_atomic(&self.path, &*g)?;
        Ok(saved)
    }

    pub fn unlink(&self) -> Result<ShareState> {
        let mut g = self.inner.write().unwrap();
        *g = ShareState::default();
        let saved = g.clone();
        write_json_atomic(&self.path, &*g)?;
        Ok(saved)
    }

    pub fn record_test(&self) -> Result<ShareState> {
        let mut g = self.inner.write().unwrap();
        g.last_publish = Utc::now().to_rfc3339();
        if !g.has_key {
            g.last_error = "no relay link configured".to_string();
        } else {
            g.seq += 1;
            g.sent.status += 1;
            g.last_ack = g.last_publish.clone();
            g.last_error.clear();
        }
        let saved = g.clone();
        write_json_atomic(&self.path, &*g)?;
        Ok(saved)
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TempSample {
    pub t: i64,
    pub v: HashMap<String, [f64; 2]>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TempsHistory {
    pub step_s: i64,
    pub samples: Vec<TempSample>,
}

pub struct TempHistoryStore {
    step_s: i64,
    cap: usize,
    last_recorded: i64,
    samples: VecDeque<TempSample>,
}

impl TempHistoryStore {
    pub fn new(step_s: i64, cap: usize) -> Self {
        Self {
            step_s: step_s.max(1),
            cap,
            last_recorded: 0,
            samples: VecDeque::with_capacity(cap),
        }
    }

    pub fn push(&mut self, t: i64, v: HashMap<String, [f64; 2]>) {
        if t - self.last_recorded < self.step_s {
            return;
        }
        self.last_recorded = t;
        if self.samples.len() >= self.cap {
            self.samples.pop_front();
        }
        self.samples.push_back(TempSample { t, v });
    }

    pub fn snapshot(&self) -> TempsHistory {
        TempsHistory {
            step_s: self.step_s,
            samples: self.samples.iter().cloned().collect(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MotionSample {
    pub t: i64,
    pub at: String,
    pub x: f64,
    pub y: f64,
    pub z: f64,
    pub v: f64,
}

pub struct MotionHistoryStore {
    cap: usize,
    samples: VecDeque<MotionSample>,
}

impl MotionHistoryStore {
    pub fn new(cap: usize) -> Self {
        Self {
            cap,
            samples: VecDeque::with_capacity(cap),
        }
    }

    pub fn push(&mut self, sample: MotionSample) {
        if self.samples.len() >= self.cap {
            self.samples.pop_front();
        }
        self.samples.push_back(sample);
    }

    pub fn snapshot(&self) -> Vec<MotionSample> {
        self.samples.iter().cloned().collect()
    }
}

pub fn write_json_atomic<T: Serialize + ?Sized>(path: &Path, val: &T) -> Result<()> {
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("create directory {}", parent.display()))?;
    }
    let tmp = path.with_extension("tmp");
    let data = serde_json::to_vec_pretty(val)?;
    std::fs::write(&tmp, data)?;
    std::fs::rename(&tmp, path)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn profile_catalog_and_flexible_cfs_rule() {
        let dir = std::env::temp_dir().join(format!("k2ctl-store-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();

        let catalog_path = dir.join("profiles.json");
        let catalog = Catalog::load(&catalog_path).unwrap();
        let saved = catalog
            .upsert(Profile {
                id: String::new(),
                vendor: "Bambu".into(),
                name: "TPU 95A".into(),
                material_type: "TPU".into(),
                min_temp: 210,
                max_temp: 230,
                pressure: 0.04,
                rfid: String::new(),
                color: "#00FF00".into(),
                colors: Vec::new(),
                density: 1.21,
                notes: String::new(),
                slicer_preset: String::new(),
                fans: None,
                cfs: None,
                warnings: Vec::new(),
                dry: None,
            })
            .unwrap();
        assert_eq!(saved.id, "bambu-tpu-95a");
        assert!(saved.flexible());
        assert!(!saved.cfs_ok().0);

        let reloaded = Catalog::load(&catalog_path).unwrap();
        assert_eq!(reloaded.all().len(), 1);

        let bays = BayStore::load(dir.join("bays.json")).unwrap();
        bays.set(BayOverride {
            box_id: 0,
            slot: 1,
            profile: "polymaker-petg".into(),
            colors: Vec::new(),
            notes: "dried".into(),
        })
        .unwrap();
        assert_eq!(bays.get(0, 1).unwrap().profile, "polymaker-petg");

        let go_bays_path = dir.join("go_bays.json");
        std::fs::write(
            &go_bays_path,
            r##"{"0/0":{"profile":"tpu-rack","colors":["#111111","#222222"]},"1/1":{"profile":"rainbow-pla","colors":["#ff0000","#00ff00"]}}"##,
        )
        .unwrap();
        let go_bays = BayStore::load(&go_bays_path).unwrap();
        assert_eq!(go_bays.get(4, 0).unwrap().profile, "tpu-rack");
        assert_eq!(go_bays.get(4, 0).unwrap().colors.len(), 2);
        assert_eq!(go_bays.get(0, 1).unwrap().profile, "rainbow-pla");
        assert_eq!(go_bays.get(0, 1).unwrap().colors, vec!["#ff0000", "#00ff00"]);

        let go_jobs_path = dir.join("go_jobs.json");
        std::fs::write(
            &go_jobs_path,
            r#"{"settings":{"currency":"$","kwh_price":0.17,"hotend_w":70,"bed_w":700,"base_w":40,"ambient_c":22,"default_kg":20,"price_per_kg":{"PLA":18}},"jobs":{"000001":{"id":"000001","file":"a.gcode","title":"A","status":"completed","start":1788404483.6,"end":1788408105.2,"total_s":3621.6,"print_s":3581.7,"filament_mm":6778.5,"bed_c":50,"nozzle_c":220,"thumb":true,"g":20.2,"cost":0.5}}}"#,
        )
        .unwrap();
        let go_jobs = JobStore::load(&go_jobs_path).unwrap();
        let snap = go_jobs.snapshot();
        assert_eq!(snap.totals.jobs, 1);
        assert_eq!(snap.jobs[0].id, "000001");
        assert_eq!(snap.jobs[0].start, 1788404484);
        assert!(snap.jobs[0].thumb);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn jobs_and_share_persist() {
        let dir = std::env::temp_dir().join(format!("k2ctl-jobs-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();

        let jobs = JobStore::load(dir.join("jobs.json")).unwrap();
        let updated = jobs
            .update_settings(serde_json::json!({ "currency": "EUR", "kwh_price": 0.28 }))
            .unwrap();
        assert_eq!(updated.currency, "EUR");
        assert!((updated.kwh_price - 0.28).abs() < 1e-9);
        jobs.record_tick("benchy.gcode", "printing", 120.0, 2500.0, 60.0, 210.0);
        assert_eq!(jobs.snapshot().totals.jobs, 1);

        let share = ShareStore::load(dir.join("share.json")).unwrap();
        let linked = share.link("https://relay.example.com/chan123").unwrap();
        assert!(linked.enabled);
        assert_eq!(linked.relay_host, "relay.example.com");
        assert_eq!(linked.channel_id, "chan123");

        let _ = std::fs::remove_dir_all(&dir);
    }
}
