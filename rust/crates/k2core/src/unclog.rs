use std::future::Future;
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use anyhow::{bail, Result};
use chrono::{DateTime, Utc};
use serde::Serialize;
use tokio::sync::{mpsc, watch};

use crate::config::{UnclogConfig, UnclogMaterial};

pub const PULL_OUT: &str = "pull_out";
pub const PURGE: &str = "purge";
pub const COLD_PULL: &str = "cold_pull";
pub const CUT: &str = "cut";
pub const COOL_DOWN: &str = "cool_down";

pub const ROUTINES: &[&str] = &[PULL_OUT, PURGE, COLD_PULL, CUT, COOL_DOWN];

pub const ANS_DONE: &str = "done";
pub const ANS_AGAIN: &str = "again";
pub const ANS_CANCEL: &str = "cancel";
pub const ANS_CUT: &str = "cut";

pub const OFFER_UNLOCK: &str = "unlock_head";
pub const OFFER_GUIDE: &str = "hand_guide";

pub const GCODE_PURGE_POS: &str = "BOX_GO_TO_EXTRUDE_POS";
pub const GCODE_CUT: &str = "BOX_MOVE_TO_CUT";
pub const GCODE_WIPE: &str = "BOX_NOZZLE_CLEAN";
pub const GCODE_UNLOCK: &str = "M84";
pub const SAVE_STATE: &str = "SAVE_GCODE_STATE NAME=k2core_unclog\nM83";
pub const RESTORE_STATE: &str = "RESTORE_GCODE_STATE NAME=k2core_unclog";
pub const FAN_ON: &str = "SET_PIN PIN=fan0 VALUE=255";
pub const FAN_OFF: &str = "SET_PIN PIN=fan0 VALUE=0";

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;

pub trait UnclogMachine: Send + Sync {
    fn script(&self, gcode: String) -> BoxFuture<'static, Result<()>>;
    fn nozzle(&self) -> (f64, f64, bool);
    fn sensor(&self) -> (bool, bool);
}

#[derive(Debug, Clone, Serialize)]
pub struct Prompt {
    pub id: String,
    pub text: String,
    pub buttons: Vec<String>,
    pub waiting: bool,
}

#[derive(Debug, Clone, Serialize)]
pub struct UnclogStatus {
    pub state: String,
    pub kind: String,
    pub name: String,
    pub material: String,
    pub step: String,
    pub steps: Vec<String>,
    pub progress: f64,
    pub detail: String,
    pub prompt: Option<Prompt>,
    pub error: String,
    pub moved_mm: f64,
    pub fan_on: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub started: Option<DateTime<Utc>>,
    pub slipping: bool,
    pub offer: Vec<String>,
}

impl Default for UnclogStatus {
    fn default() -> Self {
        Self {
            state: "idle".into(),
            kind: String::new(),
            name: String::new(),
            material: String::new(),
            step: String::new(),
            steps: Vec::new(),
            progress: 0.0,
            detail: String::new(),
            prompt: None,
            error: String::new(),
            moved_mm: 0.0,
            fan_on: false,
            started: None,
            slipping: false,
            offer: Vec::new(),
        }
    }
}

pub fn heat_gcode(c: f64) -> String {
    format!("M104 S{c:.0}")
}

pub fn segments(mm: f64, speed: f64, max_s: f64) -> Vec<f64> {
    if mm == 0.0 || speed <= 0.0 {
        return Vec::new();
    }
    let sign = if mm < 0.0 { -1.0 } else { 1.0 };
    let total = mm.abs();
    let step = if speed * max_s > 0.0 {
        speed * max_s
    } else {
        total
    };
    let mut out = Vec::new();
    let mut left = total;
    while left > 1e-6 {
        let d = step.min(left);
        out.push(sign * d);
        left -= d;
    }
    out
}

pub fn extrude_gcode(mm: f64, speed: f64) -> String {
    format!("G1 E{mm:.3} F{:.0}\nM400", speed * 60.0)
}

#[derive(Debug, Clone)]
pub struct RoutineParams {
    pub material: UnclogMaterial,
    pub mm: f64,
    pub speed: f64,
}

pub struct Engine {
    pub cfg: Mutex<UnclogConfig>,
    pub machine: Arc<dyn UnclogMachine>,
    on_change: Arc<dyn Fn() + Send + Sync>,
    inner: Mutex<EngineInner>,
}

struct EngineInner {
    st: UnclogStatus,
    running: bool,
    cancel_tx: Option<watch::Sender<Option<String>>>,
    answers_tx: Option<mpsc::Sender<String>>,
    prompt_seq: u64,
    armed: bool,
    last_seen: DateTime<Utc>,
}

impl Engine {
    pub fn new(
        cfg: UnclogConfig,
        machine: Arc<dyn UnclogMachine>,
        on_change: Arc<dyn Fn() + Send + Sync>,
    ) -> Arc<Self> {
        Arc::new(Self {
            cfg: Mutex::new(cfg),
            machine,
            on_change,
            inner: Mutex::new(EngineInner {
                st: UnclogStatus::default(),
                running: false,
                cancel_tx: None,
                answers_tx: None,
                prompt_seq: 0,
                armed: false,
                last_seen: Utc::now(),
            }),
        })
    }

    pub fn update_cfg(&self, cfg: UnclogConfig) {
        *self.cfg.lock().unwrap() = cfg;
    }

    pub fn status(&self) -> UnclogStatus {
        self.inner.lock().unwrap().st.clone()
    }

    pub fn busy(&self) -> bool {
        self.inner.lock().unwrap().running
    }

    pub fn touch(&self) {
        self.inner.lock().unwrap().last_seen = Utc::now();
    }

    pub fn arm(&self, on: bool) {
        let mut g = self.inner.lock().unwrap();
        g.armed = on;
        g.last_seen = Utc::now();
    }

    pub fn watchdog(&self, now: DateTime<Utc>) -> (i64, bool) {
        let cfg = self.cfg.lock().unwrap();
        let idle_min = cfg.idle_off_min;
        drop(cfg);

        let mut g = self.inner.lock().unwrap();
        if !g.armed || idle_min == 0 {
            return (0, false);
        }
        if g.running && g.st.prompt.as_ref().map(|p| !p.waiting).unwrap_or(true) {
            g.last_seen = now;
        }
        let elapsed_s = (now - g.last_seen).num_seconds();
        let limit_s = (idle_min as i64) * 60;
        ((limit_s - elapsed_s).max(0), true)
    }

    pub fn check_watchdog(&self, now: DateTime<Utc>, target: f64) -> bool {
        if target <= 0.0 {
            self.inner.lock().unwrap().armed = false;
            return false;
        }
        let (left, armed) = self.watchdog(now);
        if !armed || left > 0 {
            return false;
        }
        self.inner.lock().unwrap().armed = false;
        true
    }

    pub fn stop(&self, why: &str) -> bool {
        let tx = {
            let g = self.inner.lock().unwrap();
            g.cancel_tx.clone()
        };
        let Some(tx) = tx else {
            return false;
        };
        let _ = tx.send(Some(format!("stopped: {why}")));
        true
    }

    pub fn answer(&self, id: &str, answer: &str) -> Result<()> {
        let ans = answer.trim().to_ascii_lowercase();
        let (cancel_tx, answers_tx, prompt_id) = {
            let mut g = self.inner.lock().unwrap();
            let Some(ref p) = g.st.prompt else {
                bail!("no prompt is shown");
            };
            if !g.running {
                bail!("no prompt is shown");
            }
            if !id.is_empty() && id != p.id {
                bail!("prompt {id} is no longer shown (now {})", p.id);
            }
            if !p.buttons.iter().any(|b| b == &ans) {
                bail!("answer must be one of {:?}", p.buttons);
            }
            g.last_seen = Utc::now();
            (g.cancel_tx.clone(), g.answers_tx.clone(), g.st.prompt.as_ref().unwrap().id.clone())
        };
        tracing::info!("unclog: prompt {prompt_id} answered {ans}");
        if ans == ANS_CANCEL {
            if let Some(tx) = cancel_tx {
                let _ = tx.send(Some("cancelled at the prompt".into()));
            }
            return Ok(());
        }
        if let Some(tx) = answers_tx {
            let _ = tx.try_send(ans);
        }
        Ok(())
    }

    pub fn begin<F>(
        self: &Arc<Self>,
        kind: &str,
        name: &str,
        material: &str,
        steps: Vec<String>,
        body: F,
    ) -> Result<()>
    where
        F: FnOnce(Arc<UnclogRun>) -> BoxFuture<'static, Result<()>> + Send + 'static,
    {
        let (cancel_tx, cancel_rx) = watch::channel(None);
        let (answers_tx, answers_rx) = mpsc::channel(2);

        {
            let mut g = self.inner.lock().unwrap();
            if g.running {
                bail!("another heat-and-unclog operation is running: stop it first");
            }
            g.running = true;
            g.cancel_tx = Some(cancel_tx);
            g.answers_tx = Some(answers_tx);
            g.last_seen = Utc::now();
            g.st = UnclogStatus {
                state: "running".into(),
                kind: kind.into(),
                name: name.into(),
                material: material.into(),
                steps,
                started: Some(Utc::now()),
                ..Default::default()
            };
        }
        (self.on_change)();

        let me = Arc::clone(self);
        tokio::spawn(async move {
            let run = Arc::new(UnclogRun {
                engine: Arc::clone(&me),
                cancel_rx: Mutex::new(cancel_rx),
                answers_rx: tokio::sync::Mutex::new(answers_rx),
                saved: Mutex::new(false),
                fan: Mutex::new(false),
            });
            let res = body(Arc::clone(&run)).await;
            run.cleanup().await;
            me.finish(&run, res);
        });
        Ok(())
    }

    fn finish(&self, run: &UnclogRun, res: Result<()>) {
        let cancel_reason = run.cancel_rx.lock().unwrap().borrow().clone();
        let mut g = self.inner.lock().unwrap();
        g.running = false;
        g.cancel_tx = None;
        g.answers_tx = None;
        g.st.prompt = None;
        match res {
            Ok(()) => {
                g.st.state = "done".into();
                g.st.step.clear();
                g.st.progress = 1.0;
            }
            Err(e) => {
                if let Some(reason) = cancel_reason {
                    g.st.state = "cancelled".into();
                    g.st.error = reason;
                } else {
                    let msg = e.to_string();
                    g.st.state = "failed".into();
                    g.st.error = msg.clone();
                    if msg.contains("extruder slipping") {
                        g.st.slipping = true;
                        g.st.offer = vec![OFFER_UNLOCK.into(), OFFER_GUIDE.into()];
                    }
                }
            }
        }
        drop(g);
        (self.on_change)();
    }

    pub fn validate_routine(
        &self,
        name: &str,
        p: RoutineParams,
        homed: bool,
    ) -> Result<(Vec<String>, f64, f64)> {
        if !ROUTINES.contains(&name) {
            bail!(
                "name must be one of {}",
                ROUTINES.join(", ")
            );
        }
        let cfg = self.cfg.lock().unwrap().clone();
        match name {
            PULL_OUT => {
                let speed = if p.speed <= 0.0 {
                    cfg.pull_speed_mm_s
                } else {
                    p.speed
                };
                Ok((
                    vec!["heat".into(), "push".into(), "pull".into(), "check".into()],
                    0.0,
                    speed,
                ))
            }
            PURGE => {
                if !homed {
                    bail!("the printer is not homed: home it first (k2core_unclog_home)");
                }
                let mm = if p.mm <= 0.0 { cfg.purge_mm } else { p.mm };
                if !(1.0..=150.0).contains(&mm) {
                    bail!("purge length must be 1..150 mm");
                }
                Ok((
                    vec!["chute".into(), "heat".into(), "purge".into(), "wipe".into()],
                    mm,
                    p.material.slow_mm_s,
                ))
            }
            COLD_PULL => {
                if p.material.pull_c <= 0.0 {
                    bail!("{} has no cold pull (it stretches): use pull out", p.material.name);
                }
                Ok((
                    vec![
                        "heat".into(),
                        "push".into(),
                        "cool".into(),
                        "pull".into(),
                        "check".into(),
                    ],
                    0.0,
                    p.material.slow_mm_s,
                ))
            }
            CUT => {
                if !homed {
                    bail!("the printer is not homed: home it first (k2core_unclog_home)");
                }
                Ok((vec!["confirm".into(), "cut".into()], 0.0, 0.0))
            }
            COOL_DOWN => Ok((vec!["fan".into(), "cool".into(), "fan_off".into()], 0.0, 0.0)),
            _ => bail!("unknown routine {name}"),
        }
    }

    pub fn run_routine(
        self: &Arc<Self>,
        name: String,
        p: RoutineParams,
        steps: Vec<String>,
        mm: f64,
        speed: f64,
    ) -> Result<()> {
        let cfg = self.cfg.lock().unwrap().clone();
        let mat = p.material.clone();
        let name_for_bg = name.clone();
        self.begin("routine", &name, &p.material.name, steps, move |run| {
            Box::pin(async move {
                match name_for_bg.as_str() {
                    PULL_OUT => run_pull_out(&run, &cfg, &mat, speed).await,
                    PURGE => run_purge(&run, &mat, mm).await,
                    COLD_PULL => run_cold_pull(&run, &cfg, &mat).await,
                    CUT => run_cut(&run).await,
                    COOL_DOWN => run_cool_down(&run, &cfg).await,
                    _ => bail!("unknown routine {name_for_bg}"),
                }
            })
        })
    }
}

pub struct UnclogRun {
    engine: Arc<Engine>,
    cancel_rx: Mutex<watch::Receiver<Option<String>>>,
    answers_rx: tokio::sync::Mutex<mpsc::Receiver<String>>,
    saved: Mutex<bool>,
    fan: Mutex<bool>,
}

impl UnclogRun {
    pub fn err(&self) -> Result<()> {
        if let Some(reason) = self.cancel_rx.lock().unwrap().borrow().clone() {
            bail!("{reason}");
        }
        Ok(())
    }

    pub fn step(&self, name: &str, detail: &str) {
        {
            let mut g = self.engine.inner.lock().unwrap();
            g.st.step = name.into();
            g.st.detail = detail.into();
        }
        (self.engine.on_change)();
    }

    pub fn progress(&self, p: f64, detail: &str) {
        {
            let mut g = self.engine.inner.lock().unwrap();
            if p >= 0.0 {
                g.st.progress = p.clamp(0.0, 1.0);
            }
            if !detail.is_empty() {
                g.st.detail = detail.into();
            }
        }
        (self.engine.on_change)();
    }

    pub async fn script(&self, gcode: &str) -> Result<()> {
        tokio::time::timeout(
            Duration::from_secs(300),
            self.engine.machine.script(gcode.to_string()),
        )
        .await
        .map_err(|_| anyhow::anyhow!("gcode timeout: {gcode}"))?
    }

    pub async fn heat(&self, c: f64) -> Result<()> {
        self.script(&heat_gcode(c)).await?;
        self.engine.arm(c > 0.0);
        Ok(())
    }

    pub async fn fan(&self, on: bool) -> Result<()> {
        self.script(if on { FAN_ON } else { FAN_OFF }).await?;
        *self.fan.lock().unwrap() = on;
        self.engine.inner.lock().unwrap().st.fan_on = on;
        Ok(())
    }

    pub async fn heat_and_wait(&self, c: f64) -> Result<()> {
        self.heat(c).await?;
        let timeout = Duration::from_secs(self.engine.cfg.lock().unwrap().heat_timeout_s);
        self.wait_temp(&format!("heating to {c:.0} C"), timeout, |t| t >= c - 3.0)
            .await
    }

    pub async fn cool_to(&self, c: f64) -> Result<()> {
        let timeout = Duration::from_secs(self.engine.cfg.lock().unwrap().cool_timeout_s);
        self.wait_temp(&format!("cooling to {c:.0} C"), timeout, |t| t <= c)
            .await
    }

    async fn wait_temp<F>(&self, what: &str, timeout: Duration, ok: F) -> Result<()>
    where
        F: Fn(f64) -> bool,
    {
        let deadline = tokio::time::Instant::now() + timeout;
        let mut last_prog = tokio::time::Instant::now() - Duration::from_secs(2);
        let mut cancel_rx = self.cancel_rx.lock().unwrap().clone();
        loop {
            let (temp, _, known) = self.engine.machine.nozzle();
            if known && ok(temp) {
                return Ok(());
            }
            if tokio::time::Instant::now() >= deadline {
                bail!("{what}: nozzle still {temp:.0} C after timeout");
            }
            if last_prog.elapsed() >= Duration::from_secs(1) {
                last_prog = tokio::time::Instant::now();
                self.progress(-1.0, &format!("{what}: nozzle {temp:.0} C"));
            }
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_millis(250)) => {}
                _ = cancel_rx.changed() => {
                    if let Some(reason) = cancel_rx.borrow().clone() {
                        bail!("{reason}");
                    }
                }
            }
        }
    }

    pub fn show(&self, text: &str, waiting: bool, buttons: &[&str]) -> String {
        let id = {
            let mut g = self.engine.inner.lock().unwrap();
            g.prompt_seq += 1;
            let id = format!("p-{}", g.prompt_seq);
            g.st.prompt = Some(Prompt {
                id: id.clone(),
                text: text.into(),
                buttons: buttons.iter().map(|s| s.to_string()).collect(),
                waiting,
            });
            id
        };
        (self.engine.on_change)();
        id
    }

    pub fn clear_prompt(&self) {
        self.engine.inner.lock().unwrap().st.prompt = None;
        (self.engine.on_change)();
    }

    pub async fn ask(&self, text: &str, buttons: &[&str]) -> Result<String> {
        // Drain stale answer if present
        if let Ok(mut rx) = self.answers_rx.try_lock() {
            while rx.try_recv().is_ok() {}
        }
        self.show(text, true, buttons);
        let mut rx = self.answers_rx.lock().await;
        let mut cancel_rx = self.cancel_rx.lock().unwrap().clone();
        let res = tokio::select! {
            ans = rx.recv() => {
                ans.ok_or_else(|| anyhow::anyhow!("answer channel closed"))
            }
            _ = cancel_rx.changed() => {
                let reason = cancel_rx.borrow().clone().unwrap_or_else(|| "cancelled".into());
                Err(anyhow::anyhow!("{reason}"))
            }
        };
        drop(rx);
        self.clear_prompt();
        res
    }

    pub fn try_answered(&self) -> Option<String> {
        let mut rx = self.answers_rx.try_lock().ok()?;
        rx.try_recv().ok()
    }

    pub async fn move_filament<F>(&self, mm: f64, speed: f64, mut until: F) -> Result<f64>
    where
        F: FnMut(f64) -> (bool, f64),
    {
        if !*self.saved.lock().unwrap() {
            self.script(SAVE_STATE).await?;
            *self.saved.lock().unwrap() = true;
        }
        let seg_s = self.engine.cfg.lock().unwrap().segment_s;
        let total = mm.abs();
        let sign = if mm < 0.0 { -1.0 } else { 1.0 };
        let step = speed * seg_s;
        let mut moved = 0.0;

        while moved < total - 1e-6 {
            self.err()?;
            let (stop, lim) = until(moved);
            if stop {
                return Ok(moved);
            }
            let limit = if lim > 0.0 && lim < total { lim } else { total };
            if moved >= limit - 1e-6 {
                return Ok(moved);
            }
            let d = step.min(limit - moved);
            self.script(&extrude_gcode(sign * d, speed)).await?;
            moved += d;
            self.engine.inner.lock().unwrap().st.moved_mm += sign * d;
            (self.engine.on_change)();
        }
        until(moved);
        Ok(moved)
    }

    async fn cleanup(&self) {
        if *self.saved.lock().unwrap() {
            let _ = self.script(RESTORE_STATE).await;
        }
        if *self.fan.lock().unwrap() {
            for _ in 0..2 {
                if self.fan(false).await.is_ok() {
                    break;
                }
            }
        }
    }
}

async fn run_pull_out(
    r: &UnclogRun,
    cfg: &UnclogConfig,
    mat: &UnclogMaterial,
    speed: f64,
) -> Result<()> {
    r.step("heat", &format!("to {:.0} C", mat.hot_c));
    r.heat_and_wait(mat.hot_c).await?;
    r.step("push", &format!("{:.0} mm", cfg.pull_push_mm));
    if cfg.pull_push_mm > 0.0 {
        r.move_filament(cfg.pull_push_mm, speed, |_| (false, 0.0))
            .await?;
    }
    loop {
        r.step("pull", "");
        r.show(
            "Pull the filament gently from the top while it backs out.",
            false,
            &[ANS_DONE, ANS_CANCEL],
        );
        let mut cleared_at = -1.0;
        let (det, known) = r.engine.machine.sensor();
        if known && !det {
            cleared_at = 0.0;
        }
        let mut slipped = false;
        let moved = r
            .move_filament(-cfg.pull_max_mm, speed, |moved| {
                if r.try_answered().as_deref() == Some(ANS_DONE) {
                    return (true, 0.0);
                }
                if cleared_at < 0.0 {
                    let (d, k) = r.engine.machine.sensor();
                    if k && !d {
                        cleared_at = moved;
                    } else if k && cfg.slip_mm > 0.0 && moved >= cfg.slip_mm - 1e-6 {
                        slipped = true;
                        return (true, 0.0);
                    }
                }
                let limit = if cleared_at >= 0.0 {
                    cfg.pull_max_mm.min(cleared_at + cfg.pull_after_clear_mm)
                } else {
                    cfg.pull_max_mm
                };
                let detail = if cleared_at >= 0.0 {
                    format!("{moved:.0} mm, sensor clear at {cleared_at:.0} mm")
                } else {
                    format!("{moved:.0} of {:.0} mm", cfg.pull_max_mm)
                };
                r.progress(0.2 + 0.7 * moved / limit.max(1.0), &detail);
                (false, limit)
            })
            .await;
        r.clear_prompt();
        let moved = moved?;
        if slipped {
            bail!(
                "extruder slipping: toolhead sensor still sees filament after {moved:.0} mm of retract"
            );
        }
        r.step("check", "");
        let ans = r
            .ask(
                "Is the filament out of the toolhead?",
                &[ANS_DONE, ANS_AGAIN, ANS_CANCEL],
            )
            .await?;
        if ans != ANS_AGAIN {
            return Ok(());
        }
    }
}

async fn run_purge(r: &UnclogRun, mat: &UnclogMaterial, mm: f64) -> Result<()> {
    r.step("chute", "moving to the purge chute");
    r.script(GCODE_PURGE_POS).await?;
    r.step("heat", &format!("to {:.0} C", mat.hot_c));
    r.heat_and_wait(mat.hot_c).await?;
    r.step("purge", &format!("{mm:.0} mm at {:.1} mm/s", mat.slow_mm_s));
    r.move_filament(mm, mat.slow_mm_s, |moved| {
        r.progress(0.2 + 0.7 * moved / mm, &format!("{moved:.0} of {mm:.0} mm"));
        (false, 0.0)
    })
    .await?;
    r.step("wipe", "");
    r.script(GCODE_WIPE).await
}

async fn run_cold_pull(r: &UnclogRun, cfg: &UnclogConfig, mat: &UnclogMaterial) -> Result<()> {
    loop {
        r.step("heat", &format!("to {:.0} C", mat.hot_c));
        r.heat_and_wait(mat.hot_c).await?;
        r.step("push", &format!("{:.0} mm", cfg.cold_push_mm));
        r.move_filament(cfg.cold_push_mm, mat.slow_mm_s, |_| (false, 0.0))
            .await?;
        r.step("cool", &format!("to {:.0} C, part fan on", mat.pull_c));
        r.heat(mat.pull_c).await?;
        r.fan(true).await?;
        r.cool_to(mat.pull_c).await?;
        r.fan(false).await?;
        r.step("pull", &format!("{:.0} mm", cfg.cold_pull_mm));
        cold_retract(r, cfg).await?;
        r.step("check", "");
        let ans = r
            .ask(
                "Did the filament come out with a clean tip?",
                &[ANS_DONE, ANS_AGAIN, ANS_CANCEL],
            )
            .await?;
        if ans != ANS_AGAIN {
            return r.heat(0.0).await;
        }
    }
}

async fn cold_retract(r: &UnclogRun, cfg: &UnclogConfig) -> Result<()> {
    r.show("Pull firmly now.", false, &[ANS_CANCEL]);
    if cfg.cold_pull_move == "force_move" {
        let mut moved = 0.0;
        let segs = segments(-cfg.cold_pull_mm, cfg.cold_pull_speed_mm_s, cfg.segment_s);
        let mut ok = true;
        for d in segs {
            if let Err(e) = r.err() {
                r.clear_prompt();
                return Err(e);
            }
            let cmd = format!(
                "FORCE_MOVE STEPPER=extruder DISTANCE={d:.3} VELOCITY={:.1}",
                cfg.cold_pull_speed_mm_s
            );
            if r.script(&cmd).await.is_err() {
                ok = false;
                break;
            }
            moved += -d;
            r.engine.inner.lock().unwrap().st.moved_mm += d;
            r.progress(
                0.6 + 0.3 * moved / cfg.cold_pull_mm.max(1.0),
                &format!("{moved:.0} of {:.0} mm", cfg.cold_pull_mm),
            );
        }
        if ok {
            r.clear_prompt();
            return Ok(());
        }
    }
    r.clear_prompt();
    r.script("SET_STEPPER_ENABLE STEPPER=extruder ENABLE=0").await?;
    let _ = r
        .ask(
            "The extruder motor is free: pull the filament out firmly by hand, then press Done.",
            &[ANS_DONE, ANS_CANCEL],
        )
        .await?;
    Ok(())
}

async fn run_cut(r: &UnclogRun) -> Result<()> {
    r.step("confirm", "");
    let ans = r
        .ask(
            "Move the head to the cutter and cut the filament?",
            &[ANS_CUT, ANS_CANCEL],
        )
        .await?;
    if ans != ANS_CUT {
        return Ok(());
    }
    r.step("cut", "moving to the cutter");
    r.script(GCODE_CUT).await?;
    r.progress(1.0, "cut");
    Ok(())
}

async fn run_cool_down(r: &UnclogRun, cfg: &UnclogConfig) -> Result<()> {
    r.step("fan", "nozzle off, part fan 100 %");
    r.heat(0.0).await?;
    r.fan(true).await?;
    r.step("cool", &format!("until under {:.0} C", cfg.cool_down_c));
    r.cool_to(cfg.cool_down_c - 0.01).await?;
    r.step("fan_off", "");
    r.fan(false).await
}
