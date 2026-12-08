use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::Mutex;

use anyhow::{bail, Result};
use chrono::{DateTime, Duration, Utc};
use k2_proto::printer::{as_float, as_string, PrinterSnapshot};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::config::{FeedDetector, FeedwatchConfig};

pub const D_CFS_WHEEL: &str = "cfs_wheel";
pub const D_EXTERNAL: &str = "external";
pub const D_HEATER: &str = "heater";
pub const D_STRAIN_GAUGE: &str = "strain_gauge";
pub const D_CAMERA: &str = "camera";
pub const D_TOOLHEAD: &str = "toolhead";

const DETECTOR_ORDER: &[(&str, &str)] = &[
    (D_CFS_WHEEL, "D1"),
    (D_EXTERNAL, "D2"),
    (D_HEATER, "D3"),
    (D_STRAIN_GAUGE, "D4"),
    (D_CAMERA, "D5"),
    (D_TOOLHEAD, "D6"),
];

pub const STATE_OK: &str = "ok";
pub const STATE_WARN: &str = "warn";
pub const STATE_ACTED: &str = "acted";

const FAN_NAMES: &[&str] = &["fan0", "fan1", "fan2", "hotend_fan", "chamber_fan"];

#[derive(Debug, Clone)]
pub struct Sample {
    pub t: DateTime<Utc>,
    pub state: String,
    pub prep: bool,
    pub filament_used: Option<f64>,
    pub velocity: Option<f64>,
    pub power: Option<f64>,
    pub box_enable: bool,
    pub wheels: HashMap<i32, f64>,
    pub filament: Option<bool>,
    pub pres: Option<Vec<f64>>,
    pub fans: HashMap<String, f64>,
    pub fan_feedback: Option<Value>,
}

#[derive(Debug, Clone, Deserialize, Serialize)]
pub struct Evidence {
    pub source: String,
    #[serde(default)]
    pub kind: String,
    pub mm: Option<f64>,
    pub runout: Option<bool>,
    #[serde(default)]
    pub verdict: String,
    pub confidence: Option<f64>,
    pub ts: Option<f64>,
}

#[derive(Debug, Clone, Serialize)]
pub struct Alarm {
    pub id: i32,
    pub kind: String,
    pub at: DateTime<Utc>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub acted_at: Option<DateTime<Utc>>,
    pub score: f64,
    pub contributors: Vec<String>,
    pub detail: String,
    pub mark: String,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct Out {
    pub available: bool,
    pub calibrated: bool,
    pub e: f64,
    pub c: f64,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub note: String,
}

#[derive(Debug, Clone, Default, Deserialize, Serialize)]
struct Counts {
    hits: i32,
    false_alarms: i32,
}

#[derive(Debug, Clone, Default, Deserialize, Serialize)]
struct RelFile {
    detectors: HashMap<String, Counts>,
    updated: Option<DateTime<Utc>>,
}

#[derive(Debug, Clone, Default)]
struct ScaleCal {
    ratios: Vec<f64>,
    scale: f64,
    calibrated: bool,
}

impl ScaleCal {
    fn reset(&mut self) {
        *self = Self::default();
    }

    fn learn(&mut self, r: f64, need: usize) {
        if self.calibrated || r == 0.0 || !r.is_finite() {
            return;
        }
        self.ratios.push(r);
        if self.ratios.len() > need {
            let drop_n = self.ratios.len() - need;
            self.ratios.drain(..drop_n);
        }
        if self.ratios.len() < need {
            return;
        }
        let mut s = self.ratios.clone();
        s.sort_by(|a, b| a.partial_cmp(b).unwrap_or(std::cmp::Ordering::Equal));
        let med = s[s.len() / 2];
        for &x in &s {
            let q = x / med;
            if !(0.5..=2.0).contains(&q) {
                self.ratios.remove(0);
                return;
            }
        }
        self.scale = med;
        self.calibrated = true;
    }

    fn refine(&mut self, r: f64) {
        if !self.calibrated || self.scale == 0.0 {
            return;
        }
        let n = r / self.scale;
        if (0.7..=1.4).contains(&n) {
            self.scale = 0.9 * self.scale + 0.1 * r;
        }
    }
}

fn ratio_evidence(n: f64) -> f64 {
    if n <= 0.3 {
        1.0
    } else if n >= 0.7 {
        -1.0
    } else {
        1.0 - 2.0 * (n - 0.3) / 0.4
    }
}

#[derive(Debug, Clone)]
struct Source {
    name: String,
    kind: String,
    pts: Vec<(DateTime<Utc>, f64)>,
    last: DateTime<Utc>,
    runout: bool,
    verdict: String,
    conf: f64,
    cal: ScaleCal,
    last_out: Out,
    accepted: usize,
}

#[derive(Debug, Clone, Default)]
struct HeaterFit {
    ok: bool,
    a: f64,
    b: f64,
    sigma: f64,
    lag_s: usize,
    corr: f64,
    samples: usize,
    fan_idx: Vec<usize>,
    fan_coef: Vec<f64>,
    sigma_w: f64,
}

#[derive(Debug, Clone, Serialize)]
pub struct WindowScore {
    pub t: DateTime<Utc>,
    pub raw: f64,
    pub score: f64,
    pub commanded_mm: f64,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub skipped: String,
}

#[derive(Debug, Clone, Default)]
pub struct ObserveResult {
    pub changed: bool,
    pub warn: bool,
    pub act: bool,
    pub alarm: Option<Alarm>,
}

#[derive(Debug, Clone, Serialize)]
pub struct DetectorStatus {
    pub id: String,
    pub name: String,
    pub enabled: bool,
    pub available: bool,
    pub calibrated: bool,
    pub e: f64,
    pub c: f64,
    pub weight: f64,
    pub learned_weight: f64,
    pub hits: i32,
    pub false_alarms: i32,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub note: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct SourceStatus {
    pub source: String,
    pub kind: String,
    pub age_s: f64,
    pub posts: usize,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub mm: Option<f64>,
    pub runout: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub verdict: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub confidence: Option<f64>,
    pub calibrated: bool,
    pub scale: f64,
    pub e: f64,
    pub c: f64,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub note: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct FeedStatus {
    pub enabled: bool,
    pub state: String,
    pub phase: String,
    pub score: f64,
    pub raw: f64,
    pub warn: f64,
    pub act: f64,
    pub window_s: u64,
    pub detectors: Vec<DetectorStatus>,
    pub sources: Vec<SourceStatus>,
    pub heater_fit: Value,
    pub cfs_wheel: Value,
    pub history: Vec<WindowScore>,
    pub last_alarm: Option<Alarm>,
    pub fan_feedback: Option<Value>,
}

pub fn reliability_factor(hits: i32, false_alarms: i32) -> f64 {
    let f = 2.0 * (hits + 1) as f64 / (hits + false_alarms + 2) as f64;
    f.clamp(0.25, 1.5)
}

pub struct FeedEngine {
    cfg: FeedwatchConfig,
    path: Option<PathBuf>,
    inner: Mutex<Inner>,
}

struct Inner {
    last_state: String,
    used_at_start: f64,
    first_extrude: Option<DateTime<Utc>>,
    samples: Vec<Sample>,
    last_eval: Option<DateTime<Utc>>,
    wheel: HashMap<i32, ScaleCal>,
    active_unit: i32,
    sources: HashMap<String, Source>,
    fit: HeaterFit,
    pres_prev: Option<Vec<f64>>,
    pres_change: usize,
    outs: HashMap<String, Out>,
    raw: f64,
    smoothed: f64,
    above_warn: usize,
    above_act: usize,
    below_warn: usize,
    low_agree: usize,
    state: String,
    history: Vec<WindowScore>,
    alarms: Vec<Alarm>,
    alarm_seq: i32,
    rel: HashMap<String, Counts>,
    fan_fb: Option<Value>,
}

impl FeedEngine {
    pub fn new(cfg: FeedwatchConfig, path: Option<PathBuf>) -> Self {
        let mut rel = HashMap::new();
        if let Some(ref p) = path {
            if let Ok(raw) = std::fs::read_to_string(p) {
                if let Ok(parsed) = serde_json::from_str::<RelFile>(&raw) {
                    rel = parsed.detectors;
                }
            }
        }
        Self {
            cfg,
            path,
            inner: Mutex::new(Inner {
                last_state: String::new(),
                used_at_start: 0.0,
                first_extrude: None,
                samples: Vec::new(),
                last_eval: None,
                wheel: HashMap::new(),
                active_unit: 0,
                sources: HashMap::new(),
                fit: HeaterFit::default(),
                pres_prev: None,
                pres_change: 0,
                outs: HashMap::new(),
                raw: 0.0,
                smoothed: 0.0,
                above_warn: 0,
                above_act: 0,
                below_warn: 0,
                low_agree: 0,
                state: STATE_OK.into(),
                history: Vec::new(),
                alarms: Vec::new(),
                alarm_seq: 0,
                rel,
                fan_fb: None,
            }),
        }
    }

    fn det(&self, name: &str) -> FeedDetector {
        let d = &self.cfg.detectors;
        match name {
            D_CFS_WHEEL => d.cfs_wheel.clone(),
            D_EXTERNAL => d.external.clone(),
            D_HEATER => d.heater.clone(),
            D_STRAIN_GAUGE => d.strain_gauge.clone(),
            D_CAMERA => d.camera.clone(),
            D_TOOLHEAD => d.toolhead.clone(),
            _ => FeedDetector {
                enable: false,
                weight: 0.0,
            },
        }
    }

    fn learned_locked(&self, rel: &HashMap<String, Counts>, name: &str) -> f64 {
        let c = rel.get(name).cloned().unwrap_or_default();
        self.det(name).weight * reliability_factor(c.hits, c.false_alarms)
    }

    pub fn evidence(&self, ev: Evidence, now: DateTime<Utc>) -> Result<()> {
        let name = ev.source.trim().to_string();
        if name.is_empty() || name.len() > 64 {
            bail!("source must be 1..64 characters");
        }
        let kind = if !ev.kind.trim().is_empty() {
            ev.kind.trim().to_string()
        } else if ev.mm.is_some() {
            "counter".into()
        } else if !ev.verdict.is_empty() {
            "verdict".into()
        } else {
            String::new()
        };

        let mut conf = ev.confidence.unwrap_or(1.0);
        if !conf.is_finite() || !(0.0..=1.0).contains(&conf) {
            bail!("confidence must be 0..1");
        }
        match kind.as_str() {
            "counter" => {
                if ev.mm.is_none() && ev.runout.is_none() {
                    bail!("a counter needs mm (cumulative measured mm) or runout");
                }
                if let Some(m) = ev.mm {
                    if !m.is_finite() {
                        bail!("mm must be a number");
                    }
                }
            }
            "verdict" => {
                if !["feeding", "not_feeding", "unknown"].contains(&ev.verdict.as_str()) {
                    bail!("verdict must be \"feeding\", \"not_feeding\" or \"unknown\"");
                }
                if ev.confidence.is_none() {
                    conf = 0.5;
                }
            }
            _ => bail!("kind must be \"counter\" or \"verdict\""),
        }

        let mut g = self.inner.lock().unwrap();
        if !g.sources.contains_key(&name) && g.sources.len() >= 32 {
            bail!("too many evidence sources (32)");
        }
        let src = g.sources.entry(name.clone()).or_insert_with(|| Source {
            name: name.clone(),
            kind: kind.clone(),
            pts: Vec::new(),
            last: now,
            runout: false,
            verdict: String::new(),
            conf: 0.0,
            cal: ScaleCal::default(),
            last_out: Out::default(),
            accepted: 0,
        });
        if src.kind != kind {
            bail!("source {name} posts {}, not {kind}", src.kind);
        }
        src.last = now;
        src.accepted += 1;
        if let Some(ro) = ev.runout {
            src.runout = ro;
        }
        if kind == "counter" {
            if let Some(mm) = ev.mm {
                src.pts.push((now, mm));
                let keep = Duration::seconds((self.cfg.window_s + self.cfg.external_stale_s + 30) as i64);
                src.pts.retain(|(t, _)| now - *t <= keep);
            }
        } else {
            src.verdict = ev.verdict;
            src.conf = conf;
        }
        Ok(())
    }

    pub fn feedback(&self, verdict: &str, id: i32) -> Result<Alarm> {
        if verdict != "false_alarm" && verdict != "real" {
            bail!("verdict must be \"false_alarm\" or \"real\"");
        }
        let mut g = self.inner.lock().unwrap();
        if g.alarms.is_empty() {
            bail!("no warning or pause to mark");
        }
        let idx = if id == 0 {
            g.alarms.len() - 1
        } else {
            g.alarms
                .iter()
                .position(|a| a.id == id)
                .ok_or_else(|| anyhow::anyhow!("no alarm {id}"))?
        };
        let mut al = g.alarms[idx].clone();
        if al.mark == verdict {
            return Ok(al);
        }
        for d in &al.contributors {
            let entry = g.rel.entry(d.clone()).or_default();
            match al.mark.as_str() {
                "real" => entry.hits = (entry.hits - 1).max(0),
                "false_alarm" => entry.false_alarms = (entry.false_alarms - 1).max(0),
                _ => {}
            }
            if verdict == "real" {
                entry.hits += 1;
            } else {
                entry.false_alarms += 1;
            }
        }
        al.mark = verdict.to_string();
        g.alarms[idx] = al.clone();
        if let Some(ref p) = self.path {
            if let Some(parent) = p.parent() {
                let _ = std::fs::create_dir_all(parent);
            }
            let rf = RelFile {
                detectors: g.rel.clone(),
                updated: Some(Utc::now()),
            };
            if let Ok(text) = serde_json::to_string_pretty(&rf) {
                let tmp = p.with_extension("json.tmp");
                if std::fs::write(&tmp, text + "\n").is_ok() {
                    let _ = std::fs::rename(&tmp, p);
                }
            }
        }
        Ok(al)
    }

    pub fn observe(&self, s: Sample) -> ObserveResult {
        let mut g = self.inner.lock().unwrap();
        let mut res = ObserveResult::default();
        let from = g.state.clone();

        // Track print lifecycle
        let prev = g.last_state.clone();
        g.last_state = s.state.clone();
        if s.state == "printing" {
            if prev != "printing" && prev != "paused" {
                g.used_at_start = s.filament_used.unwrap_or(0.0);
                g.first_extrude = None;
                g.samples.clear();
                g.last_eval = None;
                g.wheel.clear();
                g.active_unit = 0;
                for src in g.sources.values_mut() {
                    src.cal.reset();
                }
                g.fit = HeaterFit::default();
                g.pres_prev = None;
                g.pres_change = 0;
                g.outs.clear();
                g.history.clear();
                g.raw = 0.0;
                g.smoothed = 0.0;
                g.above_warn = 0;
                g.above_act = 0;
                g.below_warn = 0;
                g.low_agree = 0;
                g.state = STATE_OK.into();
            } else if prev == "paused" {
                g.samples.clear();
                g.raw = 0.0;
                g.smoothed = 0.0;
                g.above_warn = 0;
                g.above_act = 0;
                g.below_warn = 0;
                g.low_agree = 0;
                g.state = STATE_OK.into();
                g.first_extrude = None;
                g.used_at_start = s.filament_used.unwrap_or(0.0);
            }
            if g.first_extrude.is_none() {
                if let Some(u) = s.filament_used {
                    if u > g.used_at_start + 0.1 {
                        g.first_extrude = Some(s.t);
                    }
                }
            }
        } else if s.state != "paused" {
            g.state = STATE_OK.into();
        }

        if let Some(ref fb) = s.fan_feedback {
            g.fan_fb = Some(fb.clone());
        }

        if self.cfg.enable && s.state == "printing" {
            if let Some(ref pres) = s.pres {
                if let Some(ref pp) = g.pres_prev {
                    if pp != pres {
                        g.pres_change += 1;
                    }
                }
                g.pres_prev = Some(pres.clone());
            }
            let keep_secs = self.cfg.heater_window_s.max(self.cfg.window_s).max(1200) + 10;
            g.samples.push(s.clone());
            g.samples
                .retain(|sm| s.t - sm.t <= Duration::seconds(keep_secs as i64));

            let do_eval = match g.last_eval {
                None => true,
                Some(last) => s.t - last >= Duration::seconds(self.cfg.eval_s as i64),
            };
            if do_eval {
                g.last_eval = Some(s.t);
                res = self.evaluate_locked(&mut g, &s);
            }
        }

        if g.state != from {
            res.changed = true;
        }
        res
    }

    fn commanded_mm(&self, g: &Inner, a: &Sample, b: &Sample) -> f64 {
        if let (Some(u0), Some(u1)) = (a.filament_used, b.filament_used) {
            return u1 - u0;
        }
        let mut sum = 0.0;
        let mut prev_t: Option<DateTime<Utc>> = None;
        for sm in &g.samples {
            if sm.t < a.t || sm.t > b.t {
                continue;
            }
            if let (Some(pt), Some(v)) = (prev_t, sm.velocity) {
                if v > 0.0 {
                    sum += v * (sm.t - pt).num_milliseconds() as f64 / 1000.0;
                }
            }
            prev_t = Some(sm.t);
        }
        sum
    }

    fn push_skip(&self, g: &mut Inner, t: DateTime<Utc>, why: &str, cmd: f64) -> ObserveResult {
        g.history.push(WindowScore {
            t,
            raw: round(g.raw, 3),
            score: round(g.smoothed, 3),
            commanded_mm: round(cmd, 2),
            skipped: why.to_string(),
        });
        g.history.retain(|h| t - h.t <= Duration::minutes(10));
        ObserveResult::default()
    }

    fn evaluate_locked(&self, g: &mut Inner, s: &Sample) -> ObserveResult {
        let now = s.t;
        let win = Duration::seconds(self.cfg.window_s as i64);
        if s.prep {
            return self.push_skip(g, now, "prep", 0.0);
        }
        let Some(first_ex) = g.first_extrude else {
            return self.push_skip(g, now, "no_extrusion_yet", 0.0);
        };
        if now - first_ex < Duration::seconds(self.cfg.start_grace_s as i64) {
            return self.push_skip(g, now, "start_grace", 0.0);
        }
        let Some(start) = g.samples.iter().rfind(|sm| sm.t <= now - win).cloned() else {
            return self.push_skip(g, now, "filling", 0.0);
        };
        if now - start.t < win - Duration::seconds(2) {
            return self.push_skip(g, now, "filling", 0.0);
        }
        let cmd = self.commanded_mm(g, &start, s);
        if cmd < self.cfg.min_commanded_mm {
            return self.push_skip(g, now, "low_commanded", cmd);
        }

        let mut outs = HashMap::new();
        outs.insert(D_CFS_WHEEL.into(), self.d_wheel(g, &start, s, cmd));
        outs.insert(D_EXTERNAL.into(), self.d_external(g, &start, s, cmd));
        outs.insert(D_HEATER.into(), Out { note: "fitting".into(), ..Default::default() });
        outs.insert(
            D_STRAIN_GAUGE.into(),
            Out {
                available: s.pres.is_some(),
                note: format!("{} changes", g.pres_change),
                ..Default::default()
            },
        );
        outs.insert(D_CAMERA.into(), self.d_camera(g, now));
        outs.insert(D_TOOLHEAD.into(), self.d_toolhead(s));

        for &(name, _) in DETECTOR_ORDER {
            if !self.det(name).enable {
                if let Some(o) = outs.get_mut(name) {
                    o.e = 0.0;
                    o.c = 0.0;
                    o.note = "disabled".into();
                }
            }
        }
        g.outs = outs.clone();

        let mut num = 0.0;
        let mut den = 0.0;
        let mut high = Vec::new();
        let mut low = Vec::new();
        for &(name, _) in DETECTOR_ORDER {
            let o = outs.get(name).cloned().unwrap_or_default();
            let w = self.learned_locked(&g.rel, name);
            num += w * o.c * o.e;
            den += w * o.c;
            if o.e > 0.0 && o.c > 0.0 && w > 0.0 {
                if w >= self.cfg.low_weight {
                    high.push(name.to_string());
                } else {
                    low.push(name.to_string());
                }
            }
        }
        let raw = if self.cfg.score == "mean" {
            let d = den.max(self.cfg.min_mass);
            if d > 1e-9 { num / d } else { 0.0 }
        } else {
            num
        };
        g.raw = raw;
        let a = self.cfg.smoothing;
        g.smoothed = a * raw + (1.0 - a) * g.smoothed;
        let score = g.smoothed;

        g.history.push(WindowScore {
            t: now,
            raw: round(raw, 3),
            score: round(score, 3),
            commanded_mm: round(cmd, 2),
            skipped: String::new(),
        });
        g.history.retain(|h| now - h.t <= Duration::minutes(10));

        if score > self.cfg.warn {
            g.above_warn += 1;
            g.below_warn = 0;
        } else {
            g.above_warn = 0;
            g.below_warn += 1;
        }
        if score > self.cfg.act {
            g.above_act += 1;
        } else {
            g.above_act = 0;
        }
        if low.len() >= 2 && score > self.cfg.act {
            g.low_agree += 1;
        } else {
            g.low_agree = 0;
        }

        let mut contributors = high.clone();
        contributors.extend(low.clone());
        let mut res = ObserveResult::default();
        match g.state.as_str() {
            STATE_OK => {
                if g.above_warn >= self.cfg.warn_windows {
                    g.state = STATE_WARN.into();
                    g.alarm_seq += 1;
                    let al = Alarm {
                        id: g.alarm_seq,
                        kind: "warn".into(),
                        at: now,
                        acted_at: None,
                        score: round(score, 3),
                        contributors,
                        detail: format!("score {score:.2} over {} s, {cmd:.1} mm commanded", self.cfg.window_s),
                        mark: String::new(),
                    };
                    g.alarms.push(al.clone());
                    if g.alarms.len() > 10 {
                        g.alarms.remove(0);
                    }
                    res.warn = true;
                    res.alarm = Some(al);
                }
            }
            STATE_WARN => {
                if g.above_act >= self.cfg.act_windows
                    && (!high.is_empty() || g.low_agree >= 2 * self.cfg.act_windows)
                {
                    g.state = STATE_ACTED.into();
                    if let Some(last) = g.alarms.last_mut() {
                        last.kind = "act".into();
                        last.acted_at = Some(now);
                        last.score = round(score, 3);
                        res.act = true;
                        res.alarm = Some(last.clone());
                    }
                } else if g.below_warn >= 2 * self.cfg.warn_windows {
                    g.state = STATE_OK.into();
                }
            }
            _ => {}
        }
        res
    }

    fn d_wheel(&self, g: &mut Inner, a: &Sample, b: &Sample, cmd: f64) -> Out {
        if !b.box_enable || b.wheels.is_empty() {
            return Out {
                note: "CFS not feeding (box.enable 0 or no wheel)".into(),
                ..Default::default()
            };
        }
        let mut moved = HashMap::new();
        for (&id, &w1) in &b.wheels {
            if let Some(&w0) = a.wheels.get(&id) {
                let d = w1 - w0;
                if d != 0.0 {
                    moved.insert(id, d);
                }
            }
        }
        if moved.len() == 1 {
            if let Some((&id, _)) = moved.iter().next() {
                g.active_unit = id;
            }
        }
        if g.active_unit == 0 {
            return Out {
                available: true,
                note: "no wheel has moved yet".into(),
                ..Default::default()
            };
        }
        let id = g.active_unit;
        let cal = g.wheel.entry(id).or_default();
        let d = moved.get(&id).copied().unwrap_or(0.0);
        let enough = cmd >= (2.0 * self.cfg.min_commanded_mm).max(35.0);
        if !cal.calibrated {
            if enough && d != 0.0 && moved.len() == 1 {
                cal.learn(d / cmd, self.cfg.calibration_windows);
            }
            return Out {
                available: true,
                calibrated: cal.calibrated,
                note: format!("unit T{id} calibrating"),
                ..Default::default()
            };
        }
        let n = d / (cal.scale * cmd);
        cal.refine(d / cmd);
        let ev = ratio_evidence(n);
        let conf = (cmd / (2.0 * self.cfg.min_commanded_mm)).clamp(0.5, 1.0);
        Out {
            available: true,
            calibrated: true,
            e: ev,
            c: conf,
            note: format!("unit T{id} ratio {n:.2}"),
        }
    }

    fn d_external(&self, g: &mut Inner, a: &Sample, b: &Sample, cmd: f64) -> Out {
        let stale = Duration::seconds(self.cfg.external_stale_s as i64);
        let enough = cmd >= 2.0 * self.cfg.min_commanded_mm;
        let mut out = Out::default();
        let mut num = 0.0;
        let mut den = 0.0;
        let mut notes = Vec::new();
        let mut names: Vec<String> = g
            .sources
            .values()
            .filter(|s| s.kind == "counter")
            .map(|s| s.name.clone())
            .collect();
        names.sort();

        for name in names {
            out.available = true;
            let Some(src) = g.sources.get_mut(&name) else {
                continue;
            };
            let mut o = Out {
                available: true,
                calibrated: src.cal.calibrated,
                ..Default::default()
            };
            if b.t - src.last > stale {
                o.note = "stale".into();
            } else if src.runout {
                o.e = 1.0;
                o.c = 1.0;
                o.note = "runout".into();
            } else if let (Some(v0), Some(v1)) = (
                value_at(&src.pts, a.t, Duration::seconds(2)),
                value_at(&src.pts, b.t, stale),
            ) {
                let d = v1 - v0;
                if !src.cal.calibrated {
                    if enough && d != 0.0 {
                        src.cal.learn(d / cmd, self.cfg.calibration_windows);
                    }
                    o.calibrated = src.cal.calibrated;
                    o.note = "calibrating".into();
                } else {
                    let n = d / (src.cal.scale * cmd);
                    src.cal.refine(d / cmd);
                    o.e = ratio_evidence(n);
                    o.c = (cmd / (2.0 * self.cfg.min_commanded_mm)).clamp(0.5, 1.0);
                    o.note = format!("ratio {n:.2}");
                }
            } else {
                o.note = "window not covered".into();
            }
            src.last_out = o.clone();
            if o.calibrated {
                out.calibrated = true;
            }
            num += o.c * o.e;
            den += o.c;
            out.c = out.c.max(o.c);
            notes.push(format!("{name}: {}", o.note));
        }
        if den > 0.0 {
            out.e = num / den;
        }
        out.note = if !out.available {
            "no external sensor has posted".into()
        } else {
            notes.join(", ")
        };
        out
    }

    fn d_camera(&self, g: &Inner, now: DateTime<Utc>) -> Out {
        let valid = Duration::seconds(self.cfg.camera_valid_s as i64);
        let mut best: Option<&Source> = None;
        for src in g.sources.values() {
            if src.kind == "verdict" && now - src.last <= valid {
                if best.map(|b| src.last > b.last).unwrap_or(true) {
                    best = Some(src);
                }
            }
        }
        let Some(src) = best else {
            return Out {
                note: "no recent camera verdict".into(),
                ..Default::default()
            };
        };
        let e = match src.verdict.as_str() {
            "not_feeding" => 1.0,
            "feeding" => -1.0,
            _ => 0.0,
        };
        Out {
            available: true,
            calibrated: true,
            e,
            c: if src.verdict == "unknown" { 0.0 } else { src.conf },
            note: format!("{}: {}", src.name, src.verdict),
        }
    }

    fn d_toolhead(&self, s: &Sample) -> Out {
        let Some(fil) = s.filament else {
            return Out {
                note: "toolhead sensor unknown".into(),
                ..Default::default()
            };
        };
        if !fil {
            Out {
                available: true,
                calibrated: true,
                e: 1.0,
                c: 1.0,
                note: "sensor empty while printing".into(),
            }
        } else {
            Out {
                available: true,
                calibrated: true,
                e: -0.2,
                c: 0.2,
                note: "sensor present".into(),
            }
        }
    }

    pub fn status(&self, now: DateTime<Utc>) -> FeedStatus {
        let g = self.inner.lock().unwrap();
        let phase = if !self.cfg.enable {
            "disabled".into()
        } else if g.last_state != "printing" {
            "not_printing".into()
        } else if g
            .history
            .last()
            .map(|h| !h.skipped.is_empty())
            .unwrap_or(false)
        {
            g.history.last().unwrap().skipped.clone()
        } else {
            "watching".into()
        };

        let mut detectors = Vec::new();
        for &(name, id) in DETECTOR_ORDER {
            let o = g.outs.get(name).cloned().unwrap_or_default();
            let c = g.rel.get(name).cloned().unwrap_or_default();
            let d = self.det(name);
            detectors.push(DetectorStatus {
                id: id.into(),
                name: name.into(),
                enabled: d.enable,
                available: o.available,
                calibrated: o.calibrated,
                e: round(o.e, 3),
                c: round(o.c, 3),
                weight: d.weight,
                learned_weight: round(self.learned_locked(&g.rel, name), 4),
                hits: c.hits,
                false_alarms: c.false_alarms,
                note: o.note,
            });
        }

        let mut src_names: Vec<String> = g.sources.keys().cloned().collect();
        src_names.sort();
        let sources = src_names
            .into_iter()
            .filter_map(|n| {
                let src = g.sources.get(&n)?;
                let age_s = round((now - src.last).num_milliseconds() as f64 / 1000.0, 1);
                Some(SourceStatus {
                    source: n,
                    kind: src.kind.clone(),
                    age_s,
                    posts: src.accepted,
                    mm: src.pts.last().map(|p| p.1),
                    runout: src.runout,
                    verdict: src.verdict.clone(),
                    confidence: if src.kind == "verdict" {
                        Some(src.conf)
                    } else {
                        None
                    },
                    calibrated: src.cal.calibrated,
                    scale: round(src.cal.scale, 4),
                    e: round(src.last_out.e, 3),
                    c: round(src.last_out.c, 3),
                    note: src.last_out.note.clone(),
                })
            })
            .collect();

        let mut units = serde_json::Map::new();
        for (id, c) in &g.wheel {
            units.insert(
                format!("T{id}"),
                json!({"calibrated": c.calibrated, "scale": round(c.scale, 4)}),
            );
        }

        FeedStatus {
            enabled: self.cfg.enable,
            state: g.state.clone(),
            phase,
            score: round(g.smoothed, 3),
            raw: round(g.raw, 3),
            warn: self.cfg.warn,
            act: self.cfg.act,
            window_s: self.cfg.window_s,
            detectors,
            sources,
            heater_fit: json!({
                "fitted": g.fit.ok,
                "baseline": round(g.fit.a, 4),
                "per_mm3_s": round(g.fit.b, 5),
                "noise": round(g.fit.sigma, 4),
                "window_noise": round(g.fit.sigma_w, 4),
                "lag_s": g.fit.lag_s,
                "correlation": round(g.fit.corr, 3),
                "samples": g.fit.samples,
                "window_s": self.cfg.heater_window_s,
            }),
            cfs_wheel: json!({
                "active_unit": g.active_unit,
                "units": units,
            }),
            history: g.history.clone(),
            last_alarm: g.alarms.last().cloned(),
            fan_feedback: g.fan_fb.clone(),
        }
    }
}

fn value_at(pts: &[(DateTime<Utc>, f64)], t: DateTime<Utc>, tol: Duration) -> Option<f64> {
    if pts.is_empty() {
        return None;
    }
    if t < pts[0].0 {
        return if pts[0].0 - t <= tol {
            Some(pts[0].1)
        } else {
            None
        };
    }
    for i in (0..pts.len()).rev() {
        if pts[i].0 <= t {
            if i == pts.len() - 1 {
                return if t - pts[i].0 <= tol {
                    Some(pts[i].1)
                } else {
                    None
                };
            }
            let (ta, va) = pts[i];
            let (tb, vb) = pts[i + 1];
            let span = (tb - ta).num_milliseconds() as f64;
            if span <= 0.0 {
                return Some(vb);
            }
            let f = (t - ta).num_milliseconds() as f64 / span;
            return Some(va + f * (vb - va));
        }
    }
    None
}

fn round(v: f64, places: i32) -> f64 {
    let p = 10.0f64.powi(places);
    (v * p).round() / p
}

pub fn feed_sample(now: DateTime<Utc>, sn: &PrinterSnapshot, prep: bool) -> Sample {
    let mut wheels = HashMap::new();
    let box_enable = as_float(sn.get("box", "enable")).map(|v| v == 1.0).unwrap_or(false);
    if let Some(box_obj) = sn.obj("box") {
        for id in 1..=4 {
            let key = format!("T{id}");
            if let Some(u) = box_obj.get(&key).and_then(|v| v.as_object()) {
                if as_string(u.get("state")) == "connect" {
                    if let Some(w) = as_float(u.get("measuring_wheel")) {
                        wheels.insert(id, w);
                    }
                }
            }
        }
    }

    let mut fans = HashMap::new();
    for &(name, obj, field) in &[
        ("fan0", "output_pin fan0", "value"),
        ("fan1", "output_pin fan1", "value"),
        ("fan2", "output_pin fan2", "value"),
        ("hotend_fan", "heater_fan hotend_fan", "speed"),
        ("chamber_fan", "temperature_fan chamber_fan", "speed"),
    ] {
        if let Some(v) = as_float(sn.get(obj, field)) {
            fans.insert(name.to_string(), v);
        }
    }

    let pres = sn
        .get("prtouch_v3", "pres_data")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| as_float(Some(x))).collect());

    let fan_feedback = sn
        .obj("fan_feedback")
        .filter(|m| !m.is_empty())
        .map(|m| Value::Object(m.iter().map(|(k, v)| (k.clone(), v.clone())).collect()));

    Sample {
        t: now,
        state: sn.print_state().to_string(),
        prep,
        filament_used: as_float(sn.get("print_stats", "filament_used")),
        velocity: as_float(sn.get("motion_report", "live_extruder_velocity")),
        power: as_float(sn.get("extruder", "power")),
        box_enable,
        wheels,
        filament: sn.filament_detected(),
        pres,
        fans,
        fan_feedback,
    }
}

#[allow(dead_code)]
fn _check_fan_names() {
    let _ = FAN_NAMES;
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reliability_factor_bounds() {
        assert!((reliability_factor(0, 0) - 1.0).abs() < 1e-9);
        assert!(reliability_factor(0, 50) >= 0.25);
        assert!(reliability_factor(50, 0) <= 1.5);
    }

    #[test]
    fn missing_toolhead_sensor_triggers_warn_and_act() {
        let mut cfg = FeedwatchConfig::default();
        cfg.start_grace_s = 0;
        cfg.eval_s = 5;
        cfg.warn_windows = 1;
        cfg.act_windows = 1;
        cfg.smoothing = 1.0;

        let eng = FeedEngine::new(cfg, None);
        let t0 = Utc::now();
        let mut saw_warn = false;
        let mut saw_act = false;
        for sec in 0..=40 {
            let t = t0 + Duration::seconds(sec);
            let res = eng.observe(Sample {
                t,
                state: "printing".into(),
                prep: false,
                filament_used: Some(sec as f64 * 0.5),
                velocity: Some(0.5),
                power: Some(0.4),
                box_enable: false,
                wheels: HashMap::new(),
                filament: Some(false),
                pres: None,
                fans: HashMap::new(),
                fan_feedback: None,
            });
            if res.warn {
                saw_warn = true;
            }
            if res.act {
                saw_act = true;
            }
        }
        assert!(saw_warn, "expected warning transition");
        assert!(saw_act, "expected act transition");
        assert_eq!(eng.status(t0 + Duration::seconds(40)).state, STATE_ACTED);
    }
}
