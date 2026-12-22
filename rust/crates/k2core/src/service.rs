use std::collections::HashMap;
use std::future::Future;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use anyhow::{bail, Result};
use chrono::{DateTime, Utc};
use k2_proto::cfs::{
    box_color, generic_code, material_code, normalize_map, parse_slot, slot_mask, CfsView,
};
use k2_proto::faults::{
    parse_klipper_fault_line, FaultRecord, CODE_CFS_OP_FAILED, CODE_FEED_ACT, CODE_FEED_WARN,
    CODE_FLEX_IN_CFS, CODE_NOT_PAUSED, CODE_PREP_FAILED, CODE_START_CHECK,
};
use k2_proto::gcodefile::{read_file, read_start};
use k2_proto::klippy::KlippyClient;
use k2_proto::materials::{flexible, rules, CFS_HUMIDITY_WARN};
use k2_proto::moonraker::{MoonrakerClient, MoonrakerOptions, RpcError};
use k2_proto::printer::{as_float, PrinterSnapshot, StateStore, HOOK_OBJECT, OBJECTS};
use serde::Serialize;
use serde_json::{json, Value};
use tokio::sync::{mpsc, watch};

use crate::config::Config;
use crate::devsock::{DevBackend, DevServer};
use crate::faults_store::{new_record, FaultStore};
use crate::feedwatch::{feed_sample, Evidence, FeedEngine};
use crate::light::{Fader, IdleTimer};
use crate::ota_service::OtaManager;
use crate::prep::{self, PrepExec, HEATERS_OFF, OP_LOAD_SLOT};
use crate::rs485::try_unjam_rs485;
use crate::safety::{ActionKind, Monitor};
use crate::sound::{beep, play_tune, tune_names, tunes};
use crate::sysinfo::SysManager;
use crate::unclog::{
    Engine as UnclogEngine, GCODE_PURGE_POS, GCODE_UNLOCK, ROUTINES, UnclogMachine,
};
use crate::wifi::{WifiManager, WifiStatus};

pub const VERSION: &str = env!("CARGO_PKG_VERSION");

#[derive(Debug, Clone, Serialize)]
pub struct StepState {
    pub name: String,
    pub state: String,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct PrepStatus {
    pub running: bool,
    pub filename: String,
    pub mode: String,
    pub stage: String,
    pub error: String,
    pub steps: Vec<StepState>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub started: Option<DateTime<Utc>>,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct CfsOp {
    pub running: bool,
    pub action: String,
    pub slot: String,
    pub step: String,
    pub stage: String,
    pub error: String,
    pub steps: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub started: Option<DateTime<Utc>>,
    pub verified: bool,
    pub purpose: String,
    pub klipper_lines: Vec<String>,
    pub offer: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub retry: Option<Value>,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct EmptyHead {
    pub active: bool,
    pub slot: String,
    pub file: String,
    pub stage: String,
    pub error: String,
    pub fault_id: String,
    pub method: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub since: Option<DateTime<Utc>>,
}

struct PendingConfirm {
    id: String,
    action: String,
    from: String,
    expires: DateTime<Utc>,
    run: Option<crate::devsock::BoxFuture<'static, Result<()>>>,
}

struct PauseWait {
    at: DateTime<Utc>,
    rec: FaultRecord,
    pause: bool,
}

pub struct Service {
    pub cfg: Mutex<Config>,
    pub mr: Arc<MoonrakerClient>,
    pub uds: Option<Arc<KlippyClient>>,
    pub st: Arc<StateStore>,
    pub faults: Arc<FaultStore>,
    pub sys: Arc<SysManager>,
    pub wifi: Arc<WifiManager>,
    pub feed: Arc<FeedEngine>,
    pub ota: Arc<OtaManager>,
    pub light: Mutex<Option<Arc<Fader>>>,
    pub unclog: Mutex<Option<Arc<UnclogEngine>>>,
    events_tx: mpsc::Sender<String>,
    inner: Mutex<ServiceInner>,
    tick_lock: tokio::sync::Mutex<()>,
}

struct ServiceInner {
    subscribed: Vec<String>,
    hook: bool,
    prep_st: PrepStatus,
    prep_cancel: Option<watch::Sender<bool>>,
    cfs_op: CfsOp,
    cfs_cancel: Option<watch::Sender<bool>>,
    empty_head: EmptyHead,
    head_slot: String,
    expect_file: String,
    job_owner: String,
    job_file: String,
    last_ps: String,
    paused_hotend_c: f64,
    paused_bed_c: f64,
    paused_chamber_c: f64,
    pending_map: HashMap<String, String>,
    confirms: HashMap<String, PendingConfirm>,
    confirm_seq: u64,
    waits: Vec<PauseWait>,
    recent_faults: HashMap<String, DateTime<Utc>>,
    flex_flagged: HashMap<String, String>,
    gcode_lines: u64,
    safety: Monitor,
    light_idle: IdleTimer,
    light_auto_active: bool,
    wifi_cache: Option<WifiStatus>,
    down_since: Option<DateTime<Utc>>,
    down_logged: Option<DateTime<Utc>>,
}

impl Service {
    pub async fn new(cfg: Config) -> Arc<Self> {
        let opts = MoonrakerOptions {
            ws_url: cfg.moonraker.url.clone(),
            http_url: k2_proto::moonraker::ws_to_http(&cfg.moonraker.url),
            api_key: cfg.moonraker.api_key.clone(),
            agent_name: "k2core".into(),
            version: VERSION.into(),
            project_url: "https://github.com/sworrl/k2ctl".into(),
            reconnect_max: Duration::from_secs(cfg.moonraker.reconnect_max_s),
        };
        let mr = MoonrakerClient::new(opts);
        let uds = if cfg.klippy_uds.is_empty() {
            None
        } else {
            Some(Arc::new(KlippyClient::new(&cfg.klippy_uds)))
        };
        let st = Arc::new(StateStore::new());
        let faults = Arc::new(FaultStore::new(cfg.faults.history_max));
        let sys = Arc::new(SysManager::new(cfg.clone()));
        let wifi = Arc::new(WifiManager::new(cfg.wifi.clone()));
        let feed_path = PathBuf::from(&cfg.paths.state_dir).join("feedwatch.json");
        let feed = Arc::new(FeedEngine::new(cfg.feedwatch.clone(), Some(feed_path)));
        let ota = OtaManager::new(VERSION, cfg.to_k2_ota(), &cfg.moonraker.url);
        let (events_tx, events_rx) = mpsc::channel(32);

        let safety = Monitor::new(cfg.safety.clone());
        let light_idle = IdleTimer::new(cfg.light.idle_off_min);

        let svc = Arc::new(Self {
            cfg: Mutex::new(cfg.clone()),
            mr,
            uds,
            st,
            faults,
            sys,
            wifi,
            feed,
            ota,
            light: Mutex::new(None),
            unclog: Mutex::new(None),
            events_tx,
            tick_lock: tokio::sync::Mutex::new(()),
            inner: Mutex::new(ServiceInner {
                subscribed: Vec::new(),
                hook: false,
                prep_st: PrepStatus::default(),
                prep_cancel: None,
                cfs_op: CfsOp::default(),
                cfs_cancel: None,
                empty_head: EmptyHead::default(),
                head_slot: String::new(),
                expect_file: String::new(),
                job_owner: String::new(),
                job_file: String::new(),
                last_ps: String::new(),
                paused_hotend_c: 0.0,
                paused_bed_c: 0.0,
                paused_chamber_c: 0.0,
                pending_map: HashMap::new(),
                confirms: HashMap::new(),
                confirm_seq: 0,
                waits: Vec::new(),
                recent_faults: HashMap::new(),
                flex_flagged: HashMap::new(),
                gcode_lines: 0,
                safety,
                light_idle,
                light_auto_active: false,
                wifi_cache: None,
                down_since: None,
                down_logged: None,
            }),
        });

        // Init Fader
        let s_light_send = Arc::clone(&svc);
        let send_fn: crate::light::SendFn = Arc::new(move |g| {
            let s = Arc::clone(&s_light_send);
            Box::pin(async move { s.mr.http_gcode(&g).await })
        });
        let s_light_cur = Arc::clone(&svc);
        let cur_fn: crate::light::ReadDutyFn = Arc::new(move || {
            let s = Arc::clone(&s_light_cur);
            Box::pin(async move { s.light_duty().await })
        });
        *svc.light.lock().unwrap() = Some(Fader::new(
            cfg.light.steps_per_s,
            cfg.light.gamma,
            send_fn,
            Some(cur_fn),
        ));

        // Init Unclog
        let umach: Arc<dyn UnclogMachine> = Arc::new(ServiceUnclogMachine {
            svc: Arc::clone(&svc),
        });
        let s_change = Arc::clone(&svc);
        *svc.unclog.lock().unwrap() = Some(UnclogEngine::new(
            cfg.unclog.clone(),
            umach,
            Arc::new(move || s_change.emit("unclog")),
        ));

        svc.register_methods().await;
        svc.spawn_event_loop(events_rx);
        svc
    }

    pub fn emit(&self, reason: &str) {
        let _ = self.events_tx.try_send(reason.to_string());
    }

    fn spawn_event_loop(self: &Arc<Self>, mut rx: mpsc::Receiver<String>) {
        let me = Arc::clone(self);
        tokio::spawn(async move {
            while let Some(reason) = rx.recv().await {
                let st = me.status().await;
                let _ = me
                    .mr
                    .send_event("state", json!({"reason": reason, "status": st}))
                    .await;
                tokio::time::sleep(Duration::from_millis(500)).await;
            }
        });
    }

    async fn register_methods(self: &Arc<Self>) {
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_status", move |_| {
                let s = Arc::clone(&s);
                async move { Ok(s.status().await) }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_print_check", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_print_check(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_print_start", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_print_start(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_print_request", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_print_request(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_print_cancel", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_print_cancel(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_print_load_resume", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_print_load_resume(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_cfs_map", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_cfs_map(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_cfs_set", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_cfs_set(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_cfs_action", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_cfs_action(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_fault_list", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_fault_list(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_fault_clear", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_fault_clear(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_power_loss", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_power_loss(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_confirm", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_confirm(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_light", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_light(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_beep", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_beep(p).await }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_sound", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_sound(p).await }
            })
            .await;

        self.mr
            .handle("k2core_material_rules", move |_| async move {
                Ok(json!({
                    "families": rules(),
                    "cfs_humidity_warn": CFS_HUMIDITY_WARN,
                }))
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_tunes", move |_| {
                let s = Arc::clone(&s);
                async move {
                    let snd = s.cfg.lock().unwrap().sound.clone();
                    Ok(json!({
                        "tunes": tunes(),
                        "names": tune_names(""),
                        "complete_names": tune_names("complete"),
                        "alert_names": tune_names("alert"),
                        "complete": snd.complete_tune,
                        "start": snd.start_tune,
                        "fault": snd.fault_tune,
                        "load": snd.load_tune,
                        "unclog": snd.unclog_tune,
                    }))
                }
            })
            .await;

        let s = Arc::clone(self);
        self.mr
            .handle("k2core_config_get", move |_| {
                let s = Arc::clone(&s);
                async move { Ok(json!(s.cfg.lock().unwrap().redacted())) }
            })
            .await;

        // Wi-Fi
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_wifi_status", move |_| {
                let s = Arc::clone(&s);
                async move { s.m_wifi_status().await }
            })
            .await;
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_wifi_scan", move |_| {
                let s = Arc::clone(&s);
                async move { s.m_wifi_scan().await }
            })
            .await;
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_wifi_connect", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_wifi_connect(p).await }
            })
            .await;
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_wifi_forget", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_wifi_forget(p).await }
            })
            .await;

        // System
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_system_info", move |_| {
                let s = Arc::clone(&s);
                async move { s.m_system_info().await }
            })
            .await;
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_system_reboot", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_system_reboot(p).await }
            })
            .await;
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_system_logs", move |_| {
                let s = Arc::clone(&s);
                async move { s.m_system_logs().await }
            })
            .await;
        let s = Arc::clone(self);
        self.mr
            .handle("k2core_system_update", move |p| {
                let s = Arc::clone(&s);
                async move { s.m_system_update(p).await }
            })
            .await;

        // Unclog
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_heat", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_heat(p).await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_jog", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_jog(p).await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_stop", move |_| {
            let s = Arc::clone(&s);
            async move {
                let eng = s.unclog_engine();
                eng.touch();
                Ok(json!({"stopping": eng.stop("k2core_unclog_stop")}))
            }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_move", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_move(p).await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_home", move |_| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_home().await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_routine", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_routine(p).await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_answer", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_answer(p).await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_cancel", move |_| {
            let s = Arc::clone(&s);
            async move {
                let eng = s.unclog_engine();
                eng.touch();
                if !eng.stop("k2core_unclog_cancel") {
                    return Err(RpcError::new(409, "nothing is running"));
                }
                Ok(json!({"cancelling": true}))
            }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_material", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_material(p).await }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_unclog_unlock", move |p| {
            let s = Arc::clone(&s);
            async move { s.m_unclog_unlock(p).await }
        }).await;

        // Feedwatch
        let s = Arc::clone(self);
        self.mr.handle("k2core_feed_status", move |_| {
            let s = Arc::clone(&s);
            async move { Ok(json!(s.feed.status(Utc::now()))) }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_feed_evidence", move |p| {
            let s = Arc::clone(&s);
            async move {
                let ev: Evidence = serde_json::from_value(p)
                    .map_err(|e| RpcError::new(400, format!("bad arguments: {e}")))?;
                s.feed
                    .evidence(ev, Utc::now())
                    .map_err(|e| RpcError::new(400, e.to_string()))?;
                Ok(json!({"ok": true}))
            }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_feed_feedback", move |p| {
            let s = Arc::clone(&s);
            async move {
                let verdict = p.get("verdict").and_then(|v| v.as_str()).unwrap_or("");
                let id = p.get("id").and_then(|v| v.as_i64()).unwrap_or(0) as i32;
                let al = s
                    .feed
                    .feedback(verdict, id)
                    .map_err(|e| RpcError::new(400, e.to_string()))?;
                s.emit("feed");
                Ok(json!({"alarm": al, "status": s.feed.status(Utc::now())}))
            }
        }).await;

        // OTA RPCs
        let s = Arc::clone(self);
        self.mr.handle("k2core_ota_status", move |_| {
            let s = Arc::clone(&s);
            async move { Ok(json!(s.ota.status().await)) }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_ota_check", move |_| {
            let s = Arc::clone(&s);
            async move {
                let avail = s.ota.check().await.map_err(|e| RpcError::new(502, e.to_string()))?;
                Ok(json!({"available": avail, "status": s.ota.status().await}))
            }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_ota_apply", move |p| {
            let s = Arc::clone(&s);
            async move {
                if !p.get("confirm").and_then(|v| v.as_bool()).unwrap_or(false) {
                    return Err(RpcError::new(400, "confirm must be true"));
                }
                let local = p.get("path").and_then(|v| v.as_str());
                let reboot = p.get("reboot").and_then(|v| v.as_bool()).unwrap_or(true);
                let rep = s.ota.apply(local, None, reboot).await.map_err(|e| {
                    let msg = e.to_string();
                    let code = if msg.contains("safety") || msg.contains("printing") || msg.contains("heater") { 409 } else { 500 };
                    RpcError::new(code, msg)
                })?;
                Ok(json!(rep))
            }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_ota_rollback", move |p| {
            let s = Arc::clone(&s);
            async move {
                if !p.get("confirm").and_then(|v| v.as_bool()).unwrap_or(false) {
                    return Err(RpcError::new(400, "confirm must be true"));
                }
                let target = s.ota.rollback().await.map_err(|e| RpcError::new(409, e.to_string()))?;
                Ok(json!({"rolled_back_to": target}))
            }
        }).await;
        let s = Arc::clone(self);
        self.mr.handle("k2core_ota_config", move |p| {
            let s = Arc::clone(&s);
            async move {
                let path = s.cfg.lock().unwrap().path.clone();
                let updated = s.ota.update_config(path.as_deref(), &p)
                    .map_err(|e| RpcError::new(400, e.to_string()))?;
                Ok(json!(updated))
            }
        }).await;
    }

    pub async fn wire_callbacks(self: &Arc<Self>) {
        let s_conn = Arc::clone(self);
        self.mr
            .set_on_connect(move || {
                let s = Arc::clone(&s_conn);
                tokio::spawn(async move {
                    s.emit("startup");
                    s.subscribe().await;
                });
            })
            .await;

        let s_not = Arc::clone(self);
        self.mr
            .set_on_notify(move |method, params| {
                let s = Arc::clone(&s_not);
                tokio::spawn(async move {
                    s.on_notify(&method, &params).await;
                });
            })
            .await;
    }

    async fn subscribe(self: &Arc<Self>) {
        loop {
            match self.try_subscribe().await {
                Ok(()) => return,
                Err(e) => {
                    tracing::warn!("subscribe: {e}");
                    if let Ok(info) = self.mr.call("server.info", None, Duration::from_secs(5)).await {
                        if let Some(ks) = info.get("klippy_state").and_then(|v| v.as_str()) {
                            self.st.merge(json!({"webhooks": {"state": ks}}).as_object().unwrap());
                        }
                    }
                    tokio::time::sleep(Duration::from_secs(5)).await;
                }
            }
        }
    }

    async fn try_subscribe(&self) -> Result<()> {
        let timeout = Duration::from_secs(self.cfg.lock().unwrap().moonraker.call_timeout_s);
        let list = self.mr.call("printer.objects.list", None, timeout).await?;
        let avail: Vec<String> = list
            .get("objects")
            .and_then(|v| v.as_array())
            .map(|a| a.iter().filter_map(|x| x.as_str().map(String::from)).collect())
            .unwrap_or_default();

        let mut objs = serde_json::Map::new();
        let mut names = Vec::new();
        for &o in OBJECTS {
            if avail.iter().any(|x| x == o) {
                objs.insert(o.into(), Value::Null);
                names.push(o.to_string());
            }
        }
        let res = self
            .mr
            .call(
                "printer.objects.subscribe",
                Some(json!({"objects": objs})),
                timeout,
            )
            .await?;
        self.st.reset();
        if let Some(status) = res.get("status").and_then(|v| v.as_object()) {
            self.st.merge(status);
        }
        let has_hook = avail.iter().any(|x| x == HOOK_OBJECT);
        {
            let mut g = self.inner.lock().unwrap();
            g.subscribed = names.clone();
            g.hook = has_hook;
        }
        tracing::info!(
            "subscribed to {} objects, hook installed: {}",
            names.len(),
            has_hook
        );
        self.emit("klippy");
        Ok(())
    }

    async fn on_notify(self: &Arc<Self>, method: &str, params: &Value) {
        match method {
            "notify_status_update" => {
                if let Some(arr) = params.as_array() {
                    if let Some(first) = arr.first().and_then(|v| v.as_object()) {
                        self.st.merge(first);
                    }
                }
            }
            "notify_gcode_response" => {
                if let Some(lines) = params.as_array() {
                    for l in lines {
                        if let Some(txt) = l.as_str() {
                            self.handle_gcode_line(txt);
                        }
                    }
                }
            }
            "notify_klippy_ready" => {
                let me = Arc::clone(self);
                tokio::spawn(async move { me.subscribe().await });
            }
            "notify_klippy_shutdown" => {
                self.st.merge(json!({"webhooks": {"state": "shutdown"}}).as_object().unwrap());
            }
            "notify_klippy_disconnected" => {
                self.st.merge(json!({"webhooks": {"state": "startup"}}).as_object().unwrap());
                self.inner.lock().unwrap().subscribed.clear();
            }
            _ => {}
        }
    }

    pub async fn run_loops(self: &Arc<Self>, shutdown: watch::Receiver<bool>) {
        let s_tick = Arc::clone(self);
        let mut sd_tick = shutdown.clone();
        tokio::spawn(async move {
            loop {
                tokio::select! {
                    _ = tokio::time::sleep(Duration::from_secs(1)) => {}
                    _ = sd_tick.changed() => return,
                }
                s_tick.tick().await;
            }
        });

        let s_poll = Arc::clone(self);
        let mut sd_poll = shutdown.clone();
        tokio::spawn(async move {
            loop {
                tokio::select! {
                    _ = tokio::time::sleep(Duration::from_secs(5)) => {}
                    _ = sd_poll.changed() => return,
                }
                s_poll.poll().await;
            }
        });

        let s_wifi = Arc::clone(self);
        let mut sd_wifi = shutdown.clone();
        tokio::spawn(async move {
            loop {
                let enabled = s_wifi.cfg.lock().unwrap().wifi.enabled;
                if enabled {
                    let wm = Arc::clone(&s_wifi.wifi);
                    if let Ok(Ok(st)) = tokio::task::spawn_blocking(move || wm.status()).await {
                        s_wifi.inner.lock().unwrap().wifi_cache = Some(st);
                    }
                }
                tokio::select! {
                    _ = tokio::time::sleep(Duration::from_secs(30)) => {}
                    _ = sd_wifi.changed() => return,
                }
            }
        });
    }

    async fn poll(&self) {
        let names = self.inner.lock().unwrap().subscribed.clone();
        if !self.mr.is_connected() {
            if let Some(ref uds) = self.uds {
                let mut objs = serde_json::Map::new();
                for &n in OBJECTS {
                    objs.insert(n.into(), Value::Null);
                }
                if let Ok(res) = uds
                    .call("objects/query", Some(json!({"objects": objs})), Duration::from_secs(10))
                    .await
                {
                    if let Some(status) = res.get("status").and_then(|v| v.as_object()) {
                        self.st.merge(status);
                    }
                } else {
                    self.st.merge(json!({"webhooks": {"state": "unreachable"}}).as_object().unwrap());
                }
            }
            return;
        }
        if names.is_empty() {
            return;
        }
        let mut objs = serde_json::Map::new();
        for n in names {
            objs.insert(n, Value::Null);
        }
        let timeout = Duration::from_secs(self.cfg.lock().unwrap().moonraker.call_timeout_s);
        if let Ok(res) = self
            .mr
            .call(
                "printer.objects.query",
                Some(json!({"objects": objs})),
                timeout,
            )
            .await
        {
            if let Some(status) = res.get("status").and_then(|v| v.as_object()) {
                self.st.merge(status);
            }
        }
    }

    pub async fn tick(self: &Arc<Self>) {
        let _guard = self.tick_lock.lock().await;
        let now = Utc::now();
        let sn = self.st.snapshot();

        self.track_job(&sn).await;
        self.track_head(&sn);
        let busy = self.busy();

        let actions = self.inner.lock().unwrap().safety.tick(now, &sn, busy);
        for act in actions {
            self.do_safety(act, &sn).await;
        }

        self.check_cfs_materials(&sn);
        self.check_light_idle(now, &sn, busy);
        self.check_unclog(now, &sn).await;
        self.check_feed(now, &sn).await;
        self.check_waits(now, &sn).await;
        self.expire_confirms(now);
    }

    fn unclog_engine(&self) -> Arc<UnclogEngine> {
        self.unclog.lock().unwrap().as_ref().unwrap().clone()
    }

    fn busy(&self) -> bool {
        let g = self.inner.lock().unwrap();
        g.prep_st.running || g.cfs_op.running
    }

    pub async fn gcode(&self, script: &str) -> Result<()> {
        let timeout = Duration::from_secs(self.cfg.lock().unwrap().moonraker.call_timeout_s);
        if self.mr.is_connected() {
            return self.mr.script(script, timeout).await;
        }
        if let Some(ref uds) = self.uds {
            tracing::warn!("MOONRAKER DOWN: sending {:?} through klippy uds", script);
            uds.call("gcode/script", Some(json!({"script": script})), timeout)
                .await?;
            return Ok(());
        }
        bail!("Moonraker is down and no Klipper socket is configured")
    }

    async fn print_action(&self, action: &str) -> Result<()> {
        let timeout = Duration::from_secs(self.cfg.lock().unwrap().moonraker.call_timeout_s);
        if self.mr.is_connected() {
            if self
                .mr
                .call(&format!("printer.print.{action}"), None, timeout)
                .await
                .is_ok()
            {
                return Ok(());
            }
        }
        let g = match action {
            "pause" => "PAUSE",
            "cancel" => "CANCEL_PRINT",
            "resume" => "RESUME",
            _ => bail!("unknown print action {action}"),
        };
        self.gcode(g).await
    }

    fn add_fault(&self, mut rec: FaultRecord) -> FaultRecord {
        rec = self.faults.add(rec);
        tracing::warn!("fault {} {}: {} {}", rec.code, rec.key, rec.message, rec.raw_msg);
        let mr = Arc::clone(&self.mr);
        let rec_clone = rec.clone();
        tokio::spawn(async move {
            let _ = mr.send_event("fault", json!(rec_clone)).await;
        });
        let snd = self.cfg.lock().unwrap().sound.clone();
        if snd.on_fault {
            std::thread::spawn(move || {
                let _ = play_tune(&snd, &snd.fault_tune);
            });
        }
        rec
    }

    fn handle_gcode_line(&self, line: &str) {
        {
            let mut g = self.inner.lock().unwrap();
            g.gcode_lines += 1;
            if g.cfs_op.running
                && (line.starts_with("!!") || line.to_ascii_lowercase().contains("due to error"))
            {
                g.cfs_op.klipper_lines.push(line.to_string());
            }
        }
        let Some(raw) = parse_klipper_fault_line(line) else {
            return;
        };
        let now = Utc::now();
        let vals_json = serde_json::to_string(&raw.values).unwrap_or_default();
        let dedupe = format!("{}|{vals_json}", raw.key);
        {
            let mut g = self.inner.lock().unwrap();
            if let Some(&prev) = g.recent_faults.get(&dedupe) {
                if now - prev < chrono::Duration::seconds(5) {
                    return;
                }
            }
            g.recent_faults.insert(dedupe, now);
            g.recent_faults.retain(|_, &mut t| now - t <= chrono::Duration::minutes(1));
        }

        let sn = self.st.snapshot();
        let mut rec = new_record(2000 + raw.key_num, now);
        rec.raw_msg = raw.msg;
        rec.values = raw.values;
        rec.printing = sn.print_state() == "printing";
        if rec.printing && rec.source == "box" {
            rec.action = "klipper_pauses".into();
        }
        let rec = self.add_fault(rec);
        let cfg = self.cfg.lock().unwrap().faults.clone();
        if rec.printing && rec.severity == "error" {
            let pause = cfg.pause_if_not_paused.contains(&rec.key);
            self.inner.lock().unwrap().waits.push(PauseWait {
                at: now + chrono::Duration::seconds(cfg.pause_wait_s as i64),
                rec,
                pause,
            });
        }
    }

    async fn track_job(&self, sn: &PrinterSnapshot) {
        let ps = sn.print_state().to_string();
        let file = sn.filename().to_string();
        let (prev, on_complete, start_tune, complete_tune) = {
            let mut g = self.inner.lock().unwrap();
            if ps == g.last_ps {
                return;
            }
            let prev = g.last_ps.clone();
            g.last_ps = ps.clone();
            if ps == "printing" && prev != "paused" {
                g.job_file = file.clone();
                if !g.expect_file.is_empty() && g.expect_file == file {
                    g.job_owner = "k2core".into();
                    g.expect_file.clear();
                } else {
                    g.job_owner = "moonraker".into();
                }
            }
            if ps == "standby" {
                g.job_owner.clear();
            }
            if !sn.active() {
                g.paused_hotend_c = 0.0;
                g.paused_bed_c = 0.0;
                g.paused_chamber_c = 0.0;
                if g.empty_head.active {
                    g.empty_head = EmptyHead::default();
                }
            }
            let cfg = self.cfg.lock().unwrap().sound.clone();
            (prev, cfg.on_complete, cfg.start_tune, cfg.complete_tune)
        };

        if ps == "complete" && prev == "printing" && on_complete && !complete_tune.is_empty() {
            let snd = self.cfg.lock().unwrap().sound.clone();
            std::thread::spawn(move || {
                let _ = play_tune(&snd, &complete_tune);
            });
        }
        if ps == "printing" && prev != "paused" && !prev.is_empty() && !start_tune.is_empty() {
            let snd = self.cfg.lock().unwrap().sound.clone();
            if snd.on_start {
                std::thread::spawn(move || {
                    let _ = play_tune(&snd, &start_tune);
                });
            }
        }
        self.emit("print_state");
    }

    fn track_head(&self, sn: &PrinterSnapshot) {
        if let Some(false) = sn.filament_detected() {
            let mut g = self.inner.lock().unwrap();
            if !g.cfs_op.running && !g.head_slot.is_empty() {
                g.head_slot.clear();
            }
        }
    }

    async fn do_safety(&self, act: crate::safety::SafetyAction, sn: &PrinterSnapshot) {
        let mut rec = new_record(act.code, Utc::now());
        rec.raw_msg = act.reason;
        rec.printing = sn.print_state() == "printing";
        if act.kind == ActionKind::HeatersOff {
            if let Err(e) = self.gcode(HEATERS_OFF).await {
                rec.raw_msg.push_str(&format!(" {HEATERS_OFF} failed: {e}"));
            }
            rec.action = "heaters_off".into();
        }
        self.add_fault(rec);
    }

    fn check_cfs_materials(&self, sn: &PrinterSnapshot) {
        let view = CfsView::from_snapshot(sn);
        if !view.present {
            return;
        }
        let mut newly_flagged = Vec::new();
        {
            let mut g = self.inner.lock().unwrap();
            let mut still = HashMap::new();
            for u in &view.units {
                if !u.connected {
                    continue;
                }
                for sl in &u.slots {
                    if !sl.loaded || !flexible(&sl.material_type) {
                        continue;
                    }
                    still.insert(sl.name.clone(), true);
                    if g.flex_flagged.get(&sl.name) == Some(&sl.material_type) {
                        continue;
                    }
                    g.flex_flagged
                        .insert(sl.name.clone(), sl.material_type.clone());
                    let mut rec = new_record(CODE_FLEX_IN_CFS, Utc::now());
                    rec.message = format!(
                        "CFS bay {} holds {}: the K2 CFS cannot feed flexible filament. Move the spool to the external spool holder.",
                        sl.name, sl.material_type
                    );
                    rec.printing = sn.print_state() == "printing";
                    newly_flagged.push(rec);
                }
            }
            g.flex_flagged.retain(|k, _| still.contains_key(k));
        }
        for r in newly_flagged {
            self.add_fault(r);
        }
    }

    fn check_light_idle(&self, now: DateTime<Utc>, sn: &PrinterSnapshot, busy: bool) {
        let ps = sn.print_state();
        let heating = sn.num("extruder", "target") > 0.0
            || sn.num("heater_bed", "target") > 0.0
            || sn.num("heater_generic chamber_heater", "target") > 0.0;
        let ready = sn.klippy_state() == "ready";
        let active_or_preheating = ready && (sn.active() || busy || heating);
        let idle = ready && !ps.is_empty() && !sn.active() && !busy && !heating;
        let duty_opt = as_float(sn.get("output_pin LED", "value"));
        let duty = duty_opt.unwrap_or(0.0);
        let (turn_on, fire_off) = {
            let mut g = self.inner.lock().unwrap();
            let turn_on = active_or_preheating && !g.light_auto_active && duty <= 0.01;
            g.light_auto_active = active_or_preheating;
            let fire_off = g.light_idle.update(now, idle, duty, duty_opt.is_some());
            (turn_on, fire_off)
        };
        if turn_on {
            self.set_light(1.0, None);
        } else if fire_off {
            self.set_light(0.0, None);
        }
    }

    async fn check_unclog(&self, now: DateTime<Utc>, sn: &PrinterSnapshot) {
        let eng = self.unclog_engine();
        if sn.print_state() == "printing" && eng.busy() {
            eng.stop("a print is printing");
        }
        if eng.check_watchdog(now, sn.num("extruder", "target")) {
            let _ = self.gcode("M104 S0").await;
        }
    }

    async fn check_feed(&self, now: DateTime<Utc>, sn: &PrinterSnapshot) {
        let prep_running = self.inner.lock().unwrap().prep_st.running;
        let res = self.feed.observe(feed_sample(now, sn, prep_running));
        if res.warn {
            if let Some(ref al) = res.alarm {
                let mut rec = new_record(CODE_FEED_WARN, now);
                rec.raw_msg = al.detail.clone();
                rec.printing = true;
                self.add_fault(rec);
            }
        }
        if res.act {
            if let Some(ref al) = res.alarm {
                let action_cfg = {
                    let cfg = self.cfg.lock().unwrap();
                    if cfg.feedwatch.action == "on_problem" {
                        cfg.print.on_problem.clone()
                    } else {
                        cfg.feedwatch.action.clone()
                    }
                };
                let mut rec = new_record(CODE_FEED_ACT, now);
                rec.raw_msg = al.detail.clone();
                rec.printing = true;
                if action_cfg != "warn" {
                    let _ = self.print_action(&action_cfg).await;
                    rec.action = format!("k2core_{action_cfg}");
                }
                self.add_fault(rec);
            }
        }
        if res.changed {
            self.emit("feed");
        }
    }

    async fn check_waits(&self, now: DateTime<Utc>, sn: &PrinterSnapshot) {
        let due = {
            let mut g = self.inner.lock().unwrap();
            let mut due = Vec::new();
            let mut keep = Vec::new();
            for w in g.waits.drain(..) {
                if now < w.at {
                    keep.push(w);
                } else {
                    due.push(w);
                }
            }
            g.waits = keep;
            due
        };
        for w in due {
            if sn.print_state() != "printing" {
                continue;
            }
            let mut rec = new_record(CODE_NOT_PAUSED, now);
            rec.raw_msg = format!(
                "{} ({}) did not pause the print within {} s.",
                w.rec.key,
                w.rec.code,
                self.cfg.lock().unwrap().faults.pause_wait_s
            );
            rec.printing = true;
            if w.pause && self.print_action("pause").await.is_ok() {
                rec.action = "k2core_paused".into();
            }
            self.add_fault(rec);
        }
    }

    fn expire_confirms(&self, now: DateTime<Utc>) {
        let expired = {
            let mut g = self.inner.lock().unwrap();
            let before = g.confirms.len();
            g.confirms.retain(|_, c| now <= c.expires);
            before != g.confirms.len()
        };
        if expired {
            self.emit("confirm");
        }
    }

    pub async fn status(&self) -> Value {
        let sn = self.st.snapshot();
        let view = CfsView::from_snapshot(&sn);
        let ota_status = self.ota.status().await;

        let (prep_st, cfs_op, job_owner, empty_head, head_slot, gcode_lines, hook, wifi_cache, confirms_json, light_idle_s) = {
            let g = self.inner.lock().unwrap();
            let mut confirms: Vec<Value> = g
                .confirms
                .values()
                .map(|c| {
                    json!({
                        "id": c.id,
                        "action": c.action,
                        "from": c.from,
                        "expires": c.expires,
                    })
                })
                .collect();
            confirms.sort_by(|a, b| a["id"].as_str().cmp(&b["id"].as_str()));
            (
                g.prep_st.clone(),
                g.cfs_op.clone(),
                g.job_owner.clone(),
                g.empty_head.clone(),
                g.head_slot.clone(),
                g.gcode_lines,
                g.hook,
                g.wifi_cache.clone(),
                confirms,
                g.light_idle.remaining(Utc::now()),
            )
        };

        let remote = self.mr.has_remote_methods();
        let unclog_st = self.unclog_engine().status();
        let feed_st = self.feed.status(Utc::now());

        json!({
            "version": VERSION,
            "klippy_state": sn.klippy_state(),
            "hook_installed": hook,
            "hook_usable": hook && remote,
            "moonraker": {
                "connected": self.mr.is_connected(),
                "remote_methods": remote,
                "gcode_responses": gcode_lines,
            },
            "toolhead": {
                "filament": sn.filament_detected(),
                "sensor_enabled": sn.get("filament_switch_sensor filament_sensor", "enabled"),
                "slot": head_slot,
            },
            "empty_head": empty_head,
            "job": {
                "state": sn.print_state(),
                "filename": sn.filename(),
                "owner": job_owner,
            },
            "prep": prep_st,
            "cfs_op": cfs_op,
            "cfs": view,
            "chamber": {
                "temp_c": sn.num("temperature_sensor chamber_temp", "temperature"),
                "target_c": sn.num("heater_generic chamber_heater", "target"),
                "fan_target_c": sn.num("temperature_fan chamber_fan", "target"),
            },
            "faults": self.faults.active(),
            "power_loss": {
                "pending": sn.power_loss_pending(),
                "filename": sn.filename(),
                "resume_supported": self.cfg.lock().unwrap().safety.power_loss_resume,
            },
            "light": {
                "value": as_float(sn.get("output_pin LED", "value")),
                "idle_off_min": self.cfg.lock().unwrap().light.idle_off_min,
                "idle_off_s": light_idle_s,
            },
            "unclog": unclog_st,
            "confirms": confirms_json,
            "wifi": wifi_cache,
            "system": self.sys.short(),
            "feedwatch": feed_st,
            "ota": ota_status,
        })
    }

    pub fn set_light(&self, level: f64, ramp_ms: Option<u64>) {
        let def_ms = self.cfg.lock().unwrap().light.ramp_ms;
        let ramp = Duration::from_millis(ramp_ms.unwrap_or(def_ms));
        if let Some(ref fader) = *self.light.lock().unwrap() {
            fader.set(level, ramp);
        }
    }

    async fn light_duty(&self) -> Result<f64> {
        let timeout = Duration::from_secs(5);
        if self.mr.is_connected() {
            if let Ok(res) = self
                .mr
                .call(
                    "printer.objects.query",
                    Some(json!({"objects": {"output_pin LED": ["value"]}})),
                    timeout,
                )
                .await
            {
                if let Some(v) = as_float(Some(&res["status"]["output_pin LED"]["value"])) {
                    return Ok(v);
                }
            }
        }
        let sn = self.st.snapshot();
        as_float(sn.get("output_pin LED", "value")).ok_or_else(|| anyhow::anyhow!("light pin unknown"))
    }

    fn resolve_file(&self, raw_name: &str) -> Result<(String, PathBuf), RpcError> {
        let name = raw_name.trim().trim_start_matches("gcodes/");
        if name.is_empty() || name.contains("..") || name.starts_with('/') {
            return Err(RpcError::new(400, format!("bad filename {name:?}")));
        }
        let gcodes = self.cfg.lock().unwrap().paths.gcodes.clone();
        let full = Path::new(&gcodes).join(name);
        if !full.is_file() {
            return Err(RpcError::new(404, format!("file {name} not found")));
        }
        Ok((name.to_string(), full))
    }

    fn build_plan(&self, p: &Value, consume_map: bool) -> Result<(prep::Plan, k2_proto::gcodefile::GcodeInfo), RpcError> {
        let filename = p.get("filename").and_then(|v| v.as_str()).unwrap_or("");
        let skip: Vec<String> = p
            .get("skip")
            .and_then(|v| v.as_array())
            .map(|a| a.iter().filter_map(|x| x.as_str().map(String::from)).collect())
            .unwrap_or_default();
        for s in &skip {
            if !prep::ALL_STEPS.contains(&s.as_str()) {
                return Err(RpcError::new(400, format!("unknown step {s:?}")));
            }
        }
        let (clean, full) = self.resolve_file(filename)?;
        let info = read_file(&full).map_err(|e| RpcError::new(500, format!("read {clean}: {e}")))?;

        let raw_map: HashMap<String, String> = p
            .get("slot_map")
            .and_then(|v| serde_json::from_value(v.clone()).ok())
            .unwrap_or_default();
        let slot_map = if !raw_map.is_empty() {
            normalize_map(&raw_map).map_err(|e| RpcError::new(400, format!("slot_map: {e}")))?
        } else {
            let mut g = self.inner.lock().unwrap();
            let map = g.pending_map.clone();
            if consume_map {
                g.pending_map.clear();
            }
            map
        };

        let sn = self.st.snapshot();
        let cfs = CfsView::from_snapshot(&sn);
        let pl = as_float(sn.get("print_stats", "power_loss"));
        let print_cfg = self.cfg.lock().unwrap().print.clone();
        let start_cmd = if self.inner.lock().unwrap().hook {
            print_cfg.hook_macro.clone()
        } else {
            "SDCARD_PRINT_FILE".into()
        };

        let plan = prep::build(&prep::Input {
            filename: &clean,
            file: &info,
            cfs: &cfs,
            slot_map: &slot_map,
            cfg: &print_cfg,
            skip: &skip,
            start_cmd: &start_cmd,
            observe: false,
            power_loss: pl.unwrap_or(0.0),
            power_loss_known: pl.is_some(),
        })
        .map_err(|e| RpcError::new(400, e.to_string()))?;

        Ok((plan, info))
    }

    async fn m_print_check(&self, p: Value) -> Result<Value, RpcError> {
        let (plan, info) = self.build_plan(&p, false)?;
        Ok(json!({
            "ok": !plan.blocked(),
            "filename": plan.filename,
            "mode": plan.mode,
            "steps": plan.step_names(),
            "problems": plan.problems,
            "file": info,
            "notes": plan.notes,
            "load_slot": plan.load_slot,
        }))
    }

    async fn m_print_start(self: &Arc<Self>, p: Value) -> Result<Value, RpcError> {
        try_unjam_rs485();
        let sn = self.st.snapshot();
        if sn.klippy_state() != "ready" {
            return Err(RpcError::new(409, format!("Klipper is not ready ({})", sn.klippy_state())));
        }
        if sn.active() {
            return Err(RpcError::new(409, format!("a print is already {}", sn.print_state())));
        }
        if self.busy() {
            return Err(RpcError::new(409, "a print start, load or unload is already running"));
        }
        if self.unclog_engine().busy() {
            return Err(RpcError::new(409, "a heat-and-unclog operation is running: stop it first"));
        }
        let discard_pl = p.get("discard_power_loss").and_then(|v| v.as_bool()).unwrap_or(false);
        if sn.power_loss_pending() && !discard_pl {
            return Err(RpcError::new(409, "a power-loss resume is pending"));
        }

        let (plan, _) = self.build_plan(&p, true)?;
        if plan.blocked() {
            return Ok(json!({
                "started": false,
                "filename": plan.filename,
                "problems": plan.problems,
            }));
        }

        let (cancel_tx, mut cancel_rx) = watch::channel(false);
        let steps: Vec<StepState> = plan
            .steps
            .iter()
            .map(|s| StepState {
                name: s.name.clone(),
                state: "pending".into(),
            })
            .collect();

        {
            let mut g = self.inner.lock().unwrap();
            if g.prep_st.running {
                return Err(RpcError::new(409, "a print start is already running"));
            }
            g.prep_st = PrepStatus {
                running: true,
                filename: plan.filename.clone(),
                mode: plan.mode.clone(),
                stage: "checking".into(),
                error: String::new(),
                steps,
                started: Some(Utc::now()),
            };
            g.prep_cancel = Some(cancel_tx);
            g.expect_file = plan.filename.clone();
        }
        self.emit("prep");

        let resp = json!({
            "started": true,
            "filename": plan.filename,
            "mode": plan.mode,
            "steps": plan.step_names(),
            "problems": plan.problems,
            "notes": plan.notes,
            "load_slot": plan.load_slot,
        });

        let me = Arc::clone(self);
        tokio::spawn(async move {
            let exec = ServicePrepExec { svc: Arc::clone(&me) };
            let step_timeout = Duration::from_secs(me.cfg.lock().unwrap().print.step_timeout_s);
            let res = prep::run_plan(&exec, &plan, step_timeout, &mut cancel_rx, |step, st| {
                {
                    let mut g = me.inner.lock().unwrap();
                    for item in &mut g.prep_st.steps {
                        if item.name == step {
                            item.state = st.into();
                        }
                    }
                    if st == "running" {
                        g.prep_st.stage = if step == prep::STEP_START {
                            "starting".into()
                        } else {
                            step.into()
                        };
                    }
                }
                me.emit("prep");
            })
            .await;

            let mut aborted = false;
            {
                let mut g = me.inner.lock().unwrap();
                g.prep_st.running = false;
                g.prep_cancel = None;
                match &res {
                    Ok(()) => g.prep_st.stage = "done".into(),
                    Err(e) => {
                        if *cancel_rx.borrow() {
                            g.prep_st.stage = "aborted".into();
                            aborted = true;
                        } else {
                            g.prep_st.stage = "failed".into();
                        }
                        g.prep_st.error = e.to_string();
                        g.expect_file.clear();
                        for s in &mut g.prep_st.steps {
                            if s.state == "pending" {
                                s.state = "skipped".into();
                            }
                        }
                    }
                }
            }
            if let Err(e) = res {
                try_unjam_rs485();
                let herr = me.gcode(HEATERS_OFF).await;
                let mut rec = new_record(CODE_PREP_FAILED, Utc::now());
                rec.raw_msg = format!("{}: {e}", plan.filename);
                rec.action = if herr.is_ok() { "heaters_off" } else { "none" }.into();
                if !aborted {
                    me.add_fault(rec);
                }
            }
            me.emit("prep");
        });

        Ok(resp)
    }

    async fn m_print_request(self: &Arc<Self>, p: Value) -> Result<Value, RpcError> {
        let filename = p.get("filename").and_then(|v| v.as_str()).unwrap_or("").to_string();
        let res = self.m_print_start(json!({"filename": filename})).await;
        if let Err(ref e) = res {
            let mut rec = new_record(CODE_PREP_FAILED, Utc::now());
            rec.raw_msg = format!("{filename}: not started. {}", e.message);
            self.add_fault(rec);
        }
        res
    }

    async fn m_print_cancel(&self, _p: Value) -> Result<Value, RpcError> {
        try_unjam_rs485();
        if let Some(tx) = self.inner.lock().unwrap().prep_cancel.clone() {
            let _ = tx.send(true);
            return Ok(json!({"aborting": true, "what": "prep"}));
        }
        let sn = self.st.snapshot();
        if sn.active() {
            self.print_action("cancel")
                .await
                .map_err(|e| RpcError::new(500, e.to_string()))?;
            return Ok(json!({"cancelled": true, "what": "print"}));
        }
        let ps = sn.print_state().to_string();
        if ["cancelled", "error", "complete"].contains(&ps.as_str()) {
            if sn.any_heater_on() {
                let _ = self.gcode(HEATERS_OFF).await;
            }
            self.gcode("SDCARD_RESET_FILE")
                .await
                .map_err(|e| RpcError::new(500, format!("SDCARD_RESET_FILE: {e}")))?;
            let cleared = self.faults.ack("");
            self.emit("print_cancel");
            return Ok(json!({
                "cancelled": true,
                "what": "reset",
                "state": ps,
                "faults_cleared": cleared,
            }));
        }
        Err(RpcError::new(
            409,
            format!("no print start or print is running (print is {ps:?})"),
        ))
    }

    async fn m_print_load_resume(self: &Arc<Self>, p: Value) -> Result<Value, RpcError> {
        let sn = self.st.snapshot();
        if sn.print_state() != "paused" {
            return Err(RpcError::new(409, "print is not paused"));
        }
        let slot = p
            .get("slot")
            .and_then(|v| v.as_str())
            .map(String::from)
            .unwrap_or_else(|| self.inner.lock().unwrap().empty_head.slot.clone());
        let Some((box_id, letter)) = parse_slot(&slot) else {
            return Err(RpcError::new(400, format!("invalid slot {slot:?}")));
        };
        let clear = p.get("clear_error").and_then(|v| v.as_bool()).unwrap_or(true);
        self.start_cfs_op("load", i32::from(box_id), letter, clear, "resume".into())
    }

    async fn m_cfs_map(&self, p: Value) -> Result<Value, RpcError> {
        let raw_map: HashMap<String, String> = serde_json::from_value(p["map"].clone())
            .map_err(|e| RpcError::new(400, format!("bad map: {e}")))?;
        let norm = normalize_map(&raw_map).map_err(|e| RpcError::new(400, e.to_string()))?;
        self.inner.lock().unwrap().pending_map = norm.clone();
        Ok(json!({"map": norm}))
    }

    pub async fn cfs_set(
        &self,
        box_id: i32,
        letter: char,
        material: &str,
        color: &str,
        refresh: bool,
    ) -> Result<Vec<String>, RpcError> {
        if !(0..=4).contains(&box_id) {
            return Err(RpcError::new(400, "box must be 0 (rack) or 1..4"));
        }
        if material.is_empty() && color.is_empty() {
            return Err(RpcError::new(400, "material or color is required"));
        }
        let mut data = String::new();
        if !material.is_empty() {
            if let Some(code) = material_code(material) {
                data = code;
            } else if let Some(gc) = generic_code(material) {
                data = gc.to_string();
            } else if box_id > 0 {
                data = material.to_string();
            } else {
                return Err(RpcError::new(400, "unknown material"));
            }
            if box_id > 0 && flexible(material) {
                return Err(RpcError::new(
                    409,
                    format!("{material} is flexible filament: load it on box 0 instead."),
                ));
            }
        }
        let mut bc = String::new();
        if !color.is_empty() {
            let trimmed = color.trim();
            let norm = if trimmed.len() == 8 && trimmed.starts_with("#0") {
                format!("#{}", &trimmed[2..])
            } else {
                trimmed.to_string()
            };
            bc = box_color(&norm).ok_or_else(|| RpcError::new(400, "color must be #rrggbb"))?;
        }

        let sn = self.st.snapshot();
        if sn.active() || self.busy() {
            return Err(RpcError::new(403, "not while printing, paused or loading"));
        }
        let view = CfsView::from_snapshot(&sn);
        let mut cmds = Vec::new();
        if box_id == 0 {
            let mut cmd = "FILAMENT_RACK_MODIFY".to_string();
            if !bc.is_empty() {
                cmd.push_str(&format!(" COLOR_VALUE={bc}"));
            }
            if !data.is_empty() {
                cmd.push_str(&format!(" MATERIAL_TYPE={data}"));
            }
            cmds.push(cmd);
        } else {
            if !['A', 'B', 'C', 'D'].contains(&letter) {
                return Err(RpcError::new(400, "slot must be A, B, C or D"));
            }
            if !view.units.iter().any(|u| i32::from(u.id) == box_id && u.connected) {
                return Err(RpcError::new(409, format!("CFS unit {box_id} is not connected")));
            }
            if !data.is_empty() {
                cmds.push(format!(
                    "BOX_MODIFY_TN_DATA ADDR={box_id} NUM={letter} PART=material_type DATA={data}"
                ));
            }
            if !bc.is_empty() {
                cmds.push(format!(
                    "BOX_MODIFY_TN_DATA ADDR={box_id} NUM={letter} PART=color_value DATA={bc}"
                ));
            }
            if refresh {
                cmds.push(format!(
                    "BOX_INFO_REFRESH ADDR={box_id} NUM={}",
                    slot_mask(letter)
                ));
            }
        }
        for c in &cmds {
            self.gcode(c)
                .await
                .map_err(|e| RpcError::new(500, format!("{c}: {e}")))?;
        }
        Ok(cmds)
    }

    async fn m_cfs_set(&self, p: Value) -> Result<Value, RpcError> {
        let box_id = p
            .get("box")
            .and_then(|v| v.as_i64())
            .ok_or_else(|| RpcError::new(400, "box must be 0..4"))? as i32;
        let letter = p
            .get("slot")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .trim()
            .to_ascii_uppercase()
            .chars()
            .next()
            .unwrap_or('\0');
        let mat = p.get("material").and_then(|v| v.as_str()).unwrap_or("");
        let col = p.get("color").and_then(|v| v.as_str()).unwrap_or("");
        let sent = self.cfs_set(box_id, letter, mat, col, false).await?;
        Ok(json!({"ok": true, "sent": sent}))
    }

    async fn m_cfs_action(self: &Arc<Self>, p: Value) -> Result<Value, RpcError> {
        let action = p.get("action").and_then(|v| v.as_str()).unwrap_or("");
        let box_opt = p.get("box").and_then(|v| v.as_i64()).map(|v| v as i32);
        let slot_str = p
            .get("slot")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .trim()
            .to_ascii_uppercase();
        let clear = p.get("clear_error").and_then(|v| v.as_bool()).unwrap_or(false);
        let sn = self.st.snapshot();
        let idle = !sn.active() && !self.busy();

        let cmd = match action {
            "refresh" => {
                let b = box_opt.filter(|&b| (1..=4).contains(&b)).ok_or_else(|| RpcError::new(400, "box must be 1..4"))?;
                let mask = if !slot_str.is_empty() {
                    let ch = slot_str.chars().next().filter(|c| ['A', 'B', 'C', 'D'].contains(c))
                        .ok_or_else(|| RpcError::new(400, "slot must be A..D"))?;
                    slot_mask(ch)
                } else {
                    15
                };
                if !idle {
                    return Err(RpcError::new(403, "refresh only when idle"));
                }
                format!("BOX_INFO_REFRESH ADDR={b} NUM={mask}")
            }
            "retry" => {
                if sn.print_state() != "paused" {
                    return Err(RpcError::new(403, "retry only while paused"));
                }
                "BOX_TNN_RETRY_PROCESS".into()
            }
            "clear_error" => {
                if sn.print_state() == "printing" || self.busy() {
                    return Err(RpcError::new(403, "not while printing"));
                }
                "BOX_ERROR_CLEAR".into()
            }
            "enable" | "disable" => {
                if !idle {
                    return Err(RpcError::new(403, "only when idle"));
                }
                let v = if action == "enable" { 1 } else { 0 };
                format!("BOX_ENABLE_CFS_PRINT ENABLE={v}")
            }
            "auto_refill_on" | "auto_refill_off" => {
                if !idle {
                    return Err(RpcError::new(403, "only when idle"));
                }
                let v = if action == "auto_refill_on" { 1 } else { 0 };
                format!("BOX_ENABLE_AUTO_REFILL ENABLE={v}")
            }
            "load" | "unload" => {
                let box_id = box_opt.unwrap_or(if action == "unload" { -1 } else { 0 });
                let letter = if action == "load" && box_id > 0 {
                    slot_str
                        .chars()
                        .next()
                        .filter(|c| ['A', 'B', 'C', 'D'].contains(c))
                        .ok_or_else(|| RpcError::new(400, "slot must be A..D"))?
                } else {
                    '\0'
                };
                return self.start_cfs_op(action, box_id, letter, clear, String::new());
            }
            "cancel" => {
                if let Some(tx) = self.inner.lock().unwrap().cfs_cancel.clone() {
                    let _ = tx.send(true);
                    return Ok(json!({"aborting": true}));
                }
                return Err(RpcError::new(409, "no load or unload is running"));
            }
            _ => return Err(RpcError::new(400, format!("unknown action {action:?}"))),
        };

        self.gcode(&cmd)
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!({"ok": true, "sent": [cmd]}))
    }

    pub fn start_cfs_op(
        self: &Arc<Self>,
        action: &str,
        box_id: i32,
        letter: char,
        clear_error: bool,
        purpose: String,
    ) -> Result<Value, RpcError> {
        let cfg = self.cfg.lock().unwrap().cfs.clone();
        if !cfg.load_unload_enabled {
            return Err(RpcError::new(403, "load and unload are off in core.json"));
        }
        let slot = if box_id == 0 {
            "rack".into()
        } else if box_id > 0 {
            format!("T{box_id}{letter}")
        } else {
            "CFS".into()
        };
        let mut steps = Vec::new();
        if clear_error {
            steps.push("BOX_ERROR_CLEAR".into());
        }
        if action == "load" {
            if box_id == 0 {
                steps.push("FILAMENT_RACK_PRE_LOAD".into());
                steps.push("FILAMENT_RACK_LOAD".into());
            } else {
                steps.extend([
                    "BOX_LOAD_MATERIAL_HEATING".into(),
                    "BOX_LOAD_MATERIAL_CUT_MATERIAL".into(),
                    "BOX_LOAD_MATERIAL_RETRUDE_MATERIAL".into(),
                    format!("BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN={slot}"),
                    format!("BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN={slot}"),
                    "BOX_LOAD_MATERIAL_END".into(),
                ]);
            }
        } else if box_id == 0 {
            steps.push("FILAMENT_RACK_QUIT_MATERIAL".into());
        } else {
            steps.push("BOX_QUIT_MATERIAL".into());
        }

        let (tx, rx) = watch::channel(false);
        {
            let mut g = self.inner.lock().unwrap();
            if g.prep_st.running || g.cfs_op.running {
                return Err(RpcError::new(409, "busy: a print start, load or unload is running"));
            }
            g.cfs_op = CfsOp {
                running: true,
                action: action.into(),
                slot: slot.clone(),
                step: String::new(),
                stage: "running".into(),
                error: String::new(),
                steps: steps.clone(),
                started: Some(Utc::now()),
                verified: false,
                purpose: purpose.clone(),
                klipper_lines: Vec::new(),
                offer: Vec::new(),
                retry: None,
            };
            g.cfs_cancel = Some(tx);
        }
        self.emit("cfs_op");

        let me = Arc::clone(self);
        let act_s = action.to_string();
        let slot_s = slot.clone();
        let steps_ret = steps.clone();
        tokio::spawn(async move {
            let mut err_msg: Option<String> = None;
            for step in &steps {
                if *rx.borrow() {
                    err_msg = Some("aborted".into());
                    break;
                }
                me.inner.lock().unwrap().cfs_op.step = step.clone();
                me.emit("cfs_op");
                if let Err(e) = me.gcode(step).await {
                    err_msg = Some(e.to_string());
                    break;
                }
            }

            // Resume print if purpose == "resume"
            if err_msg.is_none() && purpose == "resume" {
                let hot = me.inner.lock().unwrap().paused_hotend_c;
                if hot > 0.0 {
                    let _ = me.gcode(&format!("M109 S{hot:.0}")).await;
                }
                if let Err(e) = me.print_action("resume").await {
                    err_msg = Some(format!("after the load: {e}"));
                }
            }

            {
                let mut g = me.inner.lock().unwrap();
                g.cfs_op.running = false;
                g.cfs_cancel = None;
                match &err_msg {
                    None => {
                        g.cfs_op.stage = "done".into();
                        g.cfs_op.step.clear();
                        g.cfs_op.verified = true;
                        if act_s == "load" {
                            g.head_slot = slot_s.clone();
                        } else {
                            g.head_slot.clear();
                        }
                    }
                    Some(msg) => {
                        g.cfs_op.stage = if *rx.borrow() { "aborted" } else { "failed" }.into();
                        g.cfs_op.error = msg.clone();
                        g.cfs_op.offer = vec!["clear_error".into(), "retry".into()];
                    }
                }
            }
            if let Some(msg) = err_msg {
                let mut rec = new_record(CODE_CFS_OP_FAILED, Utc::now());
                rec.raw_msg = format!("{act_s} {slot_s}: {msg}");
                me.add_fault(rec);
            } else if act_s == "load" {
                let snd = me.cfg.lock().unwrap().sound.clone();
                if snd.on_load {
                    std::thread::spawn(move || {
                        let _ = play_tune(&snd, &snd.load_tune);
                    });
                }
            }
            me.emit("cfs_op");
        });

        Ok(json!({"started": true, "action": action, "slot": slot, "steps": steps_ret}))
    }

    async fn m_fault_list(&self, p: Value) -> Result<Value, RpcError> {
        let limit = p.get("limit").and_then(|v| v.as_u64()).unwrap_or(50) as usize;
        Ok(json!({
            "active": self.faults.active(),
            "history": self.faults.history(limit),
        }))
    }

    async fn m_fault_clear(&self, p: Value) -> Result<Value, RpcError> {
        let id = p.get("id").and_then(|v| v.as_str()).unwrap_or("");
        let all = p.get("all").and_then(|v| v.as_bool()).unwrap_or(false);
        let clear_motor = p.get("clear_motor").and_then(|v| v.as_bool()).unwrap_or(false);
        if id.is_empty() && !all {
            return Err(RpcError::new(400, "id or all is required"));
        }
        if clear_motor {
            if self.st.snapshot().active() || self.busy() {
                return Err(RpcError::new(403, "motor codes can only be cleared when idle"));
            }
            self.gcode("MOTOR_CLEAR_ERR_WARN_CODE NUM=0 DATA=5")
                .await
                .map_err(|e| RpcError::new(500, e.to_string()))?;
        }
        let n = self.faults.ack(if all { "" } else { id });
        if !id.is_empty() && n == 0 {
            return Err(RpcError::new(404, format!("no active fault {id}")));
        }
        self.emit("fault_cleared");
        Ok(json!({"cleared": n}))
    }

    async fn m_power_loss(&self, p: Value) -> Result<Value, RpcError> {
        let action = p.get("action").and_then(|v| v.as_str()).unwrap_or("");
        let sn = self.st.snapshot();
        if sn.active() {
            return Err(RpcError::new(409, "a print is running"));
        }
        match action {
            "discard" => {
                let uds = self
                    .uds
                    .as_ref()
                    .ok_or_else(|| RpcError::new(500, "no Klipper socket configured"))?;
                uds.call("pause_resume/cancel_continue_print", None, Duration::from_secs(10))
                    .await
                    .map_err(|e| RpcError::new(500, e.to_string()))?;
                self.emit("power_loss");
                Ok(json!({"ok": true}))
            }
            "resume" => {
                if !self.cfg.lock().unwrap().safety.power_loss_resume {
                    return Err(RpcError::new(501, "Power-loss resume is not supported."));
                }
                if !p.get("confirm").and_then(|v| v.as_bool()).unwrap_or(false) {
                    return Err(RpcError::new(400, "confirm must be true"));
                }
                if !sn.power_loss_pending() {
                    return Err(RpcError::new(409, "no power-loss resume is pending"));
                }
                let file = sn.filename().to_string();
                let start_cmd = if self.inner.lock().unwrap().hook {
                    self.cfg.lock().unwrap().print.hook_macro.clone()
                } else {
                    "SDCARD_PRINT_FILE".into()
                };
                self.inner.lock().unwrap().expect_file = file.clone();
                self.gcode(&format!("{start_cmd} FILENAME='{file}' ISCONTINUEPRINT=True"))
                    .await
                    .map_err(|e| RpcError::new(500, e.to_string()))?;
                Ok(json!({"ok": true, "filename": file}))
            }
            _ => Err(RpcError::new(400, "action must be discard or resume")),
        }
    }

    async fn m_confirm(&self, p: Value) -> Result<Value, RpcError> {
        let id = p.get("id").and_then(|v| v.as_str()).unwrap_or("");
        let accept = p.get("accept").and_then(|v| v.as_bool()).unwrap_or(false);
        let item = self.inner.lock().unwrap().confirms.remove(id);
        let Some(mut c) = item else {
            return Err(RpcError::new(404, format!("no pending confirm {id}")));
        };
        self.emit("confirm");
        if !accept {
            return Ok(json!({"ok": true, "ran": false}));
        }
        if let Some(fut) = c.run.take() {
            fut.await
                .map_err(|e| RpcError::new(500, format!("{}: {e}", c.action)))?;
        }
        Ok(json!({"ok": true, "ran": true}))
    }

    async fn m_light(&self, p: Value) -> Result<Value, RpcError> {
        let level_opt = p.get("level").and_then(|v| v.as_f64());
        let on_opt = p.get("on").and_then(|v| v.as_bool());
        let ramp_opt = p.get("ramp_ms").and_then(|v| v.as_u64());
        let level = if let Some(l) = level_opt {
            if !(0.0..=1.0).contains(&l) {
                return Err(RpcError::new(400, "level must be 0..1"));
            }
            if on_opt == Some(false) { 0.0 } else { l }
        } else if let Some(on) = on_opt {
            if on { 1.0 } else { 0.0 }
        } else {
            return Err(RpcError::new(400, "on or level is required"));
        };
        self.set_light(level, ramp_opt);
        let ms = ramp_opt.unwrap_or(self.cfg.lock().unwrap().light.ramp_ms);
        Ok(json!({"level": level, "ramp_ms": ms}))
    }

    async fn m_beep(&self, p: Value) -> Result<Value, RpcError> {
        let mut snd = self.cfg.lock().unwrap().sound.clone();
        if let Some(tune) = p.get("tune").and_then(|v| v.as_str()).filter(|t| !t.is_empty()) {
            let resolved = match tune {
                "complete" => snd.complete_tune.clone(),
                "start" => snd.start_tune.clone(),
                "fault" => snd.fault_tune.clone(),
                "load" => snd.load_tune.clone(),
                "unclog" => snd.unclog_tune.clone(),
                other => other.to_string(),
            };
            if let Some(sh) = p.get("shift").and_then(|v| v.as_str()) {
                snd.tune_shift = sh.to_string();
            }
            if let Some(tp) = p.get("tempo").and_then(|v| v.as_f64()).filter(|&t| t > 0.25 && t < 4.0) {
                snd.tune_tempo = tp;
            }
            if let Some(vol) = p.get("volume").and_then(|v| v.as_u64()).filter(|&v| (1..=50).contains(&v)) {
                snd.tune_volume = vol as u8;
            }
            let r_clone = resolved.clone();
            tokio::task::spawn_blocking(move || play_tune(&snd, &r_clone))
                .await
                .map_err(|e| RpcError::new(500, e.to_string()))?
                .map_err(|e| RpcError::new(400, e.to_string()))?;
            return Ok(json!({"ok": true, "tune": resolved}));
        }
        let secs = p.get("seconds").and_then(|v| v.as_f64()).unwrap_or(0.1);
        tokio::task::spawn_blocking(move || beep(&snd, secs))
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!({"ok": true}))
    }

    async fn m_sound(&self, p: Value) -> Result<Value, RpcError> {
        let mut patch = HashMap::new();
        let cfg_path = self.cfg.lock().unwrap().path.clone();
        {
            let mut g = self.cfg.lock().unwrap();
            for (k, dst) in [
                ("complete_tune", &mut g.sound.complete_tune as *mut String),
                ("start_tune", &mut g.sound.start_tune as *mut String),
                ("fault_tune", &mut g.sound.fault_tune as *mut String),
                ("load_tune", &mut g.sound.load_tune as *mut String),
                ("unclog_tune", &mut g.sound.unclog_tune as *mut String),
                ("tune_shift", &mut g.sound.tune_shift as *mut String),
            ] {
                if let Some(v) = p.get(k).and_then(|v| v.as_str()) {
                    unsafe { *dst = v.trim().to_string(); }
                    patch.insert(k.into(), json!(v.trim()));
                }
            }
            if let Some(v) = p.get("tune_tempo").and_then(|v| v.as_f64()) {
                g.sound.tune_tempo = v;
                patch.insert("tune_tempo".into(), json!(v));
            }
            if let Some(v) = p.get("tune_volume").and_then(|v| v.as_u64()) {
                g.sound.tune_volume = v.clamp(1, 50) as u8;
                patch.insert("tune_volume".into(), json!(g.sound.tune_volume));
            }
            for (k, b) in [
                ("on_start", p.get("on_start").and_then(|v| v.as_bool())),
                ("on_load", p.get("on_load").and_then(|v| v.as_bool())),
                ("on_complete", p.get("on_complete").and_then(|v| v.as_bool())),
                ("on_fault", p.get("on_fault").and_then(|v| v.as_bool())),
                ("enabled", p.get("enabled").and_then(|v| v.as_bool())),
            ] {
                if let Some(val) = b {
                    match k {
                        "on_start" => g.sound.on_start = val,
                        "on_load" => g.sound.on_load = val,
                        "on_complete" => g.sound.on_complete = val,
                        "on_fault" => g.sound.on_fault = val,
                        _ => g.sound.enabled = val,
                    }
                    patch.insert(k.into(), json!(val));
                }
            }
        }
        if let Some(ref cp) = cfg_path {
            if !patch.is_empty() {
                Config::patch(Path::new(cp), "sound", &patch)
                    .map_err(|e| RpcError::new(500, e.to_string()))?;
            }
        }
        let snd = self.cfg.lock().unwrap().sound.clone();
        Ok(json!({"ok": true, "sound": snd}))
    }

    async fn m_wifi_status(&self) -> Result<Value, RpcError> {
        if !self.cfg.lock().unwrap().wifi.enabled {
            return Err(RpcError::new(403, "Wi-Fi management is off in core.json"));
        }
        let wm = Arc::clone(&self.wifi);
        let st = tokio::task::spawn_blocking(move || wm.status())
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!(st))
    }

    async fn m_wifi_scan(&self) -> Result<Value, RpcError> {
        if !self.cfg.lock().unwrap().wifi.enabled {
            return Err(RpcError::new(403, "Wi-Fi management is off in core.json"));
        }
        let wm = Arc::clone(&self.wifi);
        let nets = tokio::task::spawn_blocking(move || wm.scan())
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!({"networks": nets}))
    }

    async fn m_wifi_connect(&self, p: Value) -> Result<Value, RpcError> {
        if !self.cfg.lock().unwrap().wifi.enabled {
            return Err(RpcError::new(403, "Wi-Fi management is off in core.json"));
        }
        let ssid = p.get("ssid").and_then(|v| v.as_str()).unwrap_or("").to_string();
        let psk = p.get("psk").and_then(|v| v.as_str()).unwrap_or("").to_string();
        let hidden = p.get("hidden").and_then(|v| v.as_bool()).unwrap_or(false);
        let wm = Arc::clone(&self.wifi);
        let id = tokio::task::spawn_blocking(move || wm.connect(&ssid, &psk, hidden))
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?
            .map_err(|e| RpcError::new(400, e.to_string()))?;
        Ok(json!({"ok": true, "network_id": id}))
    }

    async fn m_wifi_forget(&self, p: Value) -> Result<Value, RpcError> {
        if !self.cfg.lock().unwrap().wifi.enabled {
            return Err(RpcError::new(403, "Wi-Fi management is off in core.json"));
        }
        let ssid = p.get("ssid").and_then(|v| v.as_str()).unwrap_or("").to_string();
        let wm = Arc::clone(&self.wifi);
        let n = tokio::task::spawn_blocking(move || wm.forget(&ssid))
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!({"removed": n}))
    }

    async fn m_system_info(&self) -> Result<Value, RpcError> {
        let mut info = self.sys.info();
        if let Ok(pi) = self.mr.call("printer.info", None, Duration::from_secs(5)).await {
            if let Some(v) = pi.get("software_version").and_then(|x| x.as_str()) {
                info.klipper_version = v.to_string();
            }
        }
        if let Ok(si) = self.mr.call("server.info", None, Duration::from_secs(5)).await {
            if let Some(v) = si.get("moonraker_version").and_then(|x| x.as_str()) {
                info.moonraker_version = v.to_string();
            }
        }
        Ok(json!(info))
    }

    async fn m_system_reboot(&self, p: Value) -> Result<Value, RpcError> {
        if !p.get("confirm").and_then(|v| v.as_bool()).unwrap_or(false) {
            return Err(RpcError::new(400, "confirm must be true"));
        }
        if self.st.snapshot().active() || self.busy() {
            return Err(RpcError::new(409, "not while printing or paused"));
        }
        self.sys.reboot();
        Ok(json!({"rebooting": true}))
    }

    async fn m_system_logs(&self) -> Result<Value, RpcError> {
        let sys = Arc::clone(&self.sys);
        let (path, bytes) = tokio::task::spawn_blocking(move || sys.collect_logs(Utc::now()))
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!({"path": path, "bytes": bytes}))
    }

    async fn m_system_update(&self, p: Value) -> Result<Value, RpcError> {
        if !self.cfg.lock().unwrap().system.allow_local_update {
            return Err(RpcError::new(403, "local updates are off in core.json"));
        }
        if !p.get("confirm").and_then(|v| v.as_bool()).unwrap_or(false) {
            return Err(RpcError::new(400, "confirm must be true"));
        }
        if self.st.snapshot().active() || self.busy() {
            return Err(RpcError::new(409, "not while printing or paused"));
        }
        let raw = p.get("path").and_then(|v| v.as_str()).unwrap_or("");
        let clean = self
            .sys
            .check_update_path(raw)
            .map_err(|e| RpcError::new(400, e.to_string()))?;
        self.sys
            .start_update(&clean)
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        Ok(json!({"started": true, "path": clean}))
    }

    fn unclog_gate(&self, what: &str) -> Result<(), RpcError> {
        let sn = self.st.snapshot();
        if sn.klippy_state() != "ready" {
            return Err(RpcError::new(409, format!("Klipper is not ready ({})", sn.klippy_state())));
        }
        match sn.print_state().as_str() {
            "printing" => return Err(RpcError::new(409, "not while printing")),
            "paused" if !["heat", "jog", "purge_pos"].contains(&what) => {
                return Err(RpcError::new(409, "while paused only heat, jogs and purge_pos are allowed"));
            }
            _ => {}
        }
        if self.busy() && what != "heat" {
            return Err(RpcError::new(409, "a print start, load or unload is running"));
        }
        Ok(())
    }

    async fn m_unclog_heat(&self, p: Value) -> Result<Value, RpcError> {
        let cfg = self.cfg.lock().unwrap().clone();
        let target = if let Some(t) = p.get("temp_c").and_then(|v| v.as_f64()) {
            t
        } else if let Some(mat) = p.get("material").and_then(|v| v.as_str()).filter(|s| !s.is_empty()) {
            cfg.unclog
                .material(mat)
                .ok_or_else(|| RpcError::new(400, format!("unknown material {mat:?}")))?
                .hot_c
        } else {
            return Err(RpcError::new(400, "temp_c or material is required"));
        };
        if target > 0.0 {
            self.unclog_gate("heat")?;
        } else if self.st.snapshot().print_state() == "printing" {
            return Err(RpcError::new(409, "not while printing"));
        }
        let clamped = target > cfg.print.max_extruder_c;
        let final_t = target.min(cfg.print.max_extruder_c).max(0.0).round();
        self.gcode(&format!("M104 S{final_t:.0}"))
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        self.unclog_engine().arm(final_t > 0.0);
        self.emit("unclog");
        Ok(json!({"ok": true, "target_c": final_t, "clamped": clamped}))
    }

    async fn m_unclog_jog(&self, p: Value) -> Result<Value, RpcError> {
        let action = p.get("action").and_then(|v| v.as_str()).unwrap_or("");
        let sign = match action {
            "extrude" => 1.0,
            "retract" => -1.0,
            _ => return Err(RpcError::new(400, "action must be extrude or retract")),
        };
        let mm = p.get("mm").and_then(|v| v.as_f64()).unwrap_or(0.0);
        if !(1.0..=150.0).contains(&mm) {
            return Err(RpcError::new(400, "mm must be 1..150"));
        }
        let speed = p.get("speed").and_then(|v| v.as_f64()).unwrap_or(3.0);
        if !(0.5..=8.0).contains(&speed) {
            return Err(RpcError::new(400, "speed must be 0.5..8 mm/s"));
        }
        self.unclog_gate("jog")?;
        let eng = self.unclog_engine();
        eng.touch();
        let segs = crate::unclog::segments(sign * mm, speed, eng.cfg.lock().unwrap().segment_s);
        let seg_count = segs.len();
        let act_s = action.to_string();
        eng.begin("jog", &act_s.clone(), "", vec![act_s.clone()], move |run| {
            Box::pin(async move {
                run.step(&act_s, &format!("{mm:.0} mm at {speed:.1} mm/s"));
                run.move_filament(sign * mm, speed, |moved| {
                    run.progress(moved / mm, &format!("{moved:.0} of {mm:.0} mm"));
                    (false, 0.0)
                })
                .await
                .map(|_| ())
            })
        })
        .map_err(|e| RpcError::new(409, e.to_string()))?;
        Ok(json!({"started": true, "mm": sign * mm, "speed": speed, "segments": seg_count}))
    }

    async fn m_unclog_move(&self, p: Value) -> Result<Value, RpcError> {
        let to = p.get("to").and_then(|v| v.as_str()).unwrap_or("");
        let g = match to {
            "purge" => {
                self.unclog_gate("purge_pos")?;
                GCODE_PURGE_POS.to_string()
            }
            "access" => {
                self.unclog_gate("other")?;
                let u = self.cfg.lock().unwrap().unclog.clone();
                format!(
                    "SAVE_GCODE_STATE NAME=k2core_access\nG90\nG1 Z{:.1} F600\nG1 X{:.1} Y{:.1} F6000\nM400\nRESTORE_GCODE_STATE NAME=k2core_access",
                    u.access_z, u.access_x, u.access_y
                )
            }
            _ => return Err(RpcError::new(400, "to must be purge or access")),
        };
        let sn = self.st.snapshot();
        let axes = sn.str("toolhead", "homed_axes").to_ascii_lowercase();
        if !axes.contains('x') || !axes.contains('y') || !axes.contains('z') {
            return Err(RpcError::new(409, "printer is not homed"));
        }
        let eng = self.unclog_engine();
        eng.touch();
        let to_s = to.to_string();
        eng.begin("move", &to_s.clone(), "", vec![to_s.clone()], move |run| {
            Box::pin(async move {
                run.step(&to_s, "");
                run.script(&g).await
            })
        })
        .map_err(|e| RpcError::new(409, e.to_string()))?;
        Ok(json!({"started": true, "to": to}))
    }

    async fn m_unclog_home(&self) -> Result<Value, RpcError> {
        self.unclog_gate("other")?;
        if self.st.snapshot().active() {
            return Err(RpcError::new(409, "home only when idle"));
        }
        let eng = self.unclog_engine();
        eng.touch();
        eng.begin("home", "home", "", vec!["home".into()], |run| {
            Box::pin(async move {
                run.step("home", "G28");
                run.script("G28").await
            })
        })
        .map_err(|e| RpcError::new(409, e.to_string()))?;
        Ok(json!({"started": true}))
    }

    async fn m_unclog_routine(&self, p: Value) -> Result<Value, RpcError> {
        let name = p.get("name").and_then(|v| v.as_str()).unwrap_or("");
        if !ROUTINES.contains(&name) {
            return Err(RpcError::new(400, format!("unknown routine {name:?}")));
        }
        self.unclog_gate("routine")?;
        let mat_name = p.get("material").and_then(|v| v.as_str()).filter(|s| !s.is_empty()).unwrap_or("PLA");
        let mat = self
            .cfg
            .lock()
            .unwrap()
            .unclog
            .material(mat_name)
            .cloned()
            .ok_or_else(|| RpcError::new(400, format!("unknown material {mat_name:?}")))?;
        let mm = p.get("mm").and_then(|v| v.as_f64()).unwrap_or(0.0);
        let speed = p.get("speed").and_then(|v| v.as_f64()).unwrap_or(0.0);
        let sn = self.st.snapshot();
        let axes = sn.str("toolhead", "homed_axes").to_ascii_lowercase();
        let homed = axes.contains('x') && axes.contains('y') && axes.contains('z');
        let eng = self.unclog_engine();
        eng.touch();
        let params = crate::unclog::RoutineParams {
            material: mat.clone(),
            mm,
            speed,
        };
        let (steps, resolved_mm, resolved_speed) = eng
            .validate_routine(name, params.clone(), homed)
            .map_err(|e| RpcError::new(409, e.to_string()))?;
        let steps_ret = steps.clone();
        eng.run_routine(name.to_string(), params, steps, resolved_mm, resolved_speed)
            .map_err(|e| RpcError::new(409, e.to_string()))?;
        let snd = self.cfg.lock().unwrap().sound.clone();
        if snd.enabled && !snd.unclog_tune.is_empty() {
            std::thread::spawn(move || {
                let _ = play_tune(&snd, &snd.unclog_tune);
            });
        }
        Ok(json!({"started": true, "name": name, "material": mat.name, "steps": steps_ret}))
    }

    async fn m_unclog_answer(&self, p: Value) -> Result<Value, RpcError> {
        let id = p.get("prompt_id").and_then(|v| v.as_str()).unwrap_or("");
        let ans = p.get("answer").and_then(|v| v.as_str()).unwrap_or("");
        self.unclog_engine()
            .answer(id, ans)
            .map_err(|e| RpcError::new(409, e.to_string()))?;
        Ok(json!({"ok": true}))
    }

    async fn m_unclog_material(&self, p: Value) -> Result<Value, RpcError> {
        let name = p.get("name").and_then(|v| v.as_str()).unwrap_or("").trim().to_string();
        let del = p.get("delete").and_then(|v| v.as_bool()).unwrap_or(false);
        let cfg_path = self.cfg.lock().unwrap().path.clone();
        let max_c = self.cfg.lock().unwrap().print.max_extruder_c;
        let min_c = self.cfg.lock().unwrap().unclog.min_extrude_c;
        let mut list = self.cfg.lock().unwrap().unclog.materials.clone();

        if del {
            let before = list.len();
            list.retain(|m| !m.name.eq_ignore_ascii_case(&name));
            if list.len() == before {
                return Err(RpcError::new(404, format!("no material {name:?}")));
            }
        } else {
            let m: crate::config::UnclogMaterial = serde_json::from_value(p)
                .map_err(|e| RpcError::new(400, format!("bad material: {e}")))?;
            crate::config::validate_unclog_material(&m, min_c, max_c)
                .map_err(|e| RpcError::new(400, e.to_string()))?;
            if let Some(ex) = list.iter_mut().find(|x| x.name.eq_ignore_ascii_case(&m.name)) {
                *ex = m;
            } else {
                list.push(m);
            }
        }
        if let Some(ref cp) = cfg_path {
            let mut map = HashMap::new();
            map.insert("materials".into(), json!(list));
            Config::patch(Path::new(cp), "unclog", &map)
                .map_err(|e| RpcError::new(500, e.to_string()))?;
        }
        let next_cfg = {
            let mut g = self.cfg.lock().unwrap();
            g.unclog.materials = list.clone();
            g.unclog.clone()
        };
        self.unclog_engine().update_cfg(next_cfg);
        self.emit("unclog");
        Ok(json!({"ok": true, "materials": list}))
    }

    async fn m_unclog_unlock(&self, p: Value) -> Result<Value, RpcError> {
        if !p.get("confirm").and_then(|v| v.as_bool()).unwrap_or(false) {
            return Err(RpcError::new(400, "confirm must be true"));
        }
        self.unclog_gate("other")?;
        self.unclog_engine().touch();
        self.gcode(GCODE_UNLOCK)
            .await
            .map_err(|e| RpcError::new(500, e.to_string()))?;
        self.st.merge(json!({"toolhead": {"homed_axes": ""}}).as_object().unwrap());
        self.emit("unclog");
        Ok(json!({"ok": true, "homed": false}))
    }
}

struct ServicePrepExec {
    svc: Arc<Service>,
}

impl PrepExec for ServicePrepExec {
    fn script<'a>(&'a self, gcode: &'a str) -> prep::ExecFuture<'a, ()> {
        Box::pin(async move {
            if gcode == "SET_PIN PIN=LED VALUE=1" {
                self.svc.set_light(1.0, None);
                return Ok(());
            }
            self.svc.gcode(gcode).await
        })
    }

    fn endpoint<'a>(&'a self, method: &'a str, params: Option<Value>) -> prep::ExecFuture<'a, Value> {
        Box::pin(async move {
            let uds = self
                .svc
                .uds
                .as_ref()
                .ok_or_else(|| anyhow::anyhow!("no Klipper socket configured"))?;
            let secs = self.svc.cfg.lock().unwrap().print.endpoint_timeout_s;
            let map = uds.call(method, params, Duration::from_secs(secs)).await?;
            Ok(Value::Object(map))
        })
    }

    fn op<'a>(&'a self, op: &'a str, args: Option<Value>) -> prep::ExecFuture<'a, ()> {
        Box::pin(async move {
            if op != OP_LOAD_SLOT {
                bail!("unknown op {op:?}");
            }
            let slot = args
                .as_ref()
                .and_then(|v| v.get("slot"))
                .and_then(|v| v.as_str())
                .unwrap_or("");
            let file_loads = args
                .as_ref()
                .and_then(|v| v.get("file_loads_tool"))
                .and_then(|v| v.as_bool())
                .unwrap_or(false);
            let sn = self.svc.st.snapshot();
            let det = sn.filament_detected().unwrap_or(false);
            if det {
                if !file_loads {
                    return Ok(());
                }
            } else if file_loads {
                return Ok(());
            }
            let (box_id, letter) = parse_slot(slot)
                .ok_or_else(|| anyhow::anyhow!("bad slot {slot:?}"))?;
            self.svc
                .start_cfs_op("load", i32::from(box_id), letter, true, "prep".into())
                .map_err(|e| anyhow::anyhow!("{e}"))?;
            // Wait until CFS op finishes
            loop {
                tokio::time::sleep(Duration::from_millis(250)).await;
                let g = self.svc.inner.lock().unwrap();
                if !g.cfs_op.running {
                    if g.cfs_op.stage == "done" {
                        return Ok(());
                    }
                    bail!("prep cfs load {slot} failed: {}", g.cfs_op.error);
                }
            }
        })
    }
}

struct ServiceUnclogMachine {
    svc: Arc<Service>,
}

impl UnclogMachine for ServiceUnclogMachine {
    fn script(&self, gcode: String) -> Pin<Box<dyn Future<Output = Result<()>> + Send + 'static>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move { s.gcode(&gcode).await })
    }

    fn nozzle(&self) -> (f64, f64, bool) {
        let sn = self.svc.st.snapshot();
        let t = as_float(sn.get("extruder", "temperature"));
        let target = sn.num("extruder", "target");
        (t.unwrap_or(0.0), target, t.is_some())
    }

    fn sensor(&self) -> (bool, bool) {
        match self.svc.st.snapshot().filament_detected() {
            Some(v) => (v, true),
            None => (false, false),
        }
    }
}

pub struct ServiceDevBackend {
    pub svc: Arc<Service>,
}

impl DevBackend for ServiceDevBackend {
    fn snapshot(&self) -> PrinterSnapshot {
        self.svc.st.snapshot()
    }

    fn prep_json(&self) -> Option<Value> {
        let g = self.svc.inner.lock().unwrap();
        if !g.prep_st.running {
            return None;
        }
        let elapsed = g
            .prep_st
            .started
            .map(|st| ((Utc::now() - st).num_milliseconds() as f64 / 1000.0).max(0.0))
            .unwrap_or(0.0);
        Some(json!({
            "running": true,
            "filename": g.prep_st.filename,
            "stage": g.prep_st.stage,
            "elapsed": elapsed,
        }))
    }

    fn active_fault_json(&self) -> Option<Value> {
        let active = self.svc.faults.active();
        format_dev_fault(&active)
    }

    fn script(&self, gcode: String) -> crate::devsock::BoxFuture<'static, Result<()>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move { s.gcode(&gcode).await })
    }

    fn moonraker_call(
        &self,
        method: String,
        params: Option<Value>,
    ) -> crate::devsock::BoxFuture<'static, Result<Value>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            let timeout = Duration::from_secs(s.cfg.lock().unwrap().moonraker.call_timeout_s);
            s.mr.call(&method, params, timeout).await
        })
    }

    fn print_cancel(&self) -> crate::devsock::BoxFuture<'static, Result<Value>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            s.m_print_cancel(Value::Null)
                .await
                .map_err(|e| anyhow::anyhow!("{e}"))
        })
    }

    fn print_resume(&self) -> crate::devsock::BoxFuture<'static, Result<Value>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            s.mr.call("printer.print.resume", None, Duration::from_secs(10))
                .await
        })
    }

    fn modify_material(
        &self,
        box_id: i32,
        slot: char,
        material: String,
        color: String,
    ) -> crate::devsock::BoxFuture<'static, Result<()>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            s.cfs_set(box_id, slot, &material, &color, true)
                .await
                .map(|_| ())
                .map_err(|e| anyhow::anyhow!("{e}"))
        })
    }

    fn cfs_action(
        &self,
        box_id: i32,
        slot: char,
        action: String,
    ) -> crate::devsock::BoxFuture<'static, Result<()>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            let arg = if slot != '\0' {
                json!({"action": action, "box": box_id, "slot": slot.to_string()})
            } else {
                json!({"action": action, "box": box_id})
            };
            s.m_cfs_action(arg)
                .await
                .map(|_| ())
                .map_err(|e| anyhow::anyhow!("{e}"))
        })
    }

    fn light(&self, level: f64, ramp_ms: Option<u64>) {
        self.svc.set_light(level, ramp_ms);
    }

    fn confirm(
        &self,
        action: String,
        from: String,
        job: crate::devsock::BoxFuture<'static, Result<()>>,
    ) -> crate::devsock::BoxFuture<'static, Result<()>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            let (req_confirm, timeout_s) = {
                let c = s.cfg.lock().unwrap();
                (c.devsock.require_confirm, c.devsock.confirm_timeout_s)
            };
            if !req_confirm {
                return job.await;
            }
            {
                let mut g = s.inner.lock().unwrap();
                g.confirm_seq += 1;
                let id = format!("c-{}", g.confirm_seq);
                g.confirms.insert(
                    id.clone(),
                    PendingConfirm {
                        id,
                        action,
                        from,
                        expires: Utc::now() + chrono::Duration::seconds(timeout_s as i64),
                        run: Some(job),
                    },
                );
            }
            s.emit("confirm");
            Ok(())
        })
    }

    fn start_print(
        &self,
        filename: String,
        slot_map: HashMap<String, String>,
        _from: String,
    ) -> crate::devsock::BoxFuture<'static, Result<()>> {
        let s = Arc::clone(&self.svc);
        Box::pin(async move {
            s.m_print_start(json!({"filename": filename, "slot_map": slot_map}))
                .await
                .map(|_| ())
                .map_err(|e| anyhow::anyhow!("{e}"))
        })
    }

    fn identity(&self) -> (String, String) {
        let sn = std::process::Command::new("get_sn_mac.sh")
            .arg("sn")
            .output()
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .unwrap_or_default();
        let mac = std::process::Command::new("get_sn_mac.sh")
            .arg("mac")
            .output()
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .unwrap_or_default();
        (sn, mac)
    }
}

pub fn build_dev_server(svc: &Arc<Service>) -> Arc<DevServer> {
    let cfg = svc.cfg.lock().unwrap().clone();
    DevServer::new(
        cfg.devsock,
        cfg.print,
        cfg.paths.gcodes,
        Arc::new(ServiceDevBackend {
            svc: Arc::clone(svc),
        }),
    )
}

fn format_dev_fault(active: &[k2_proto::faults::FaultRecord]) -> Option<Value> {
    // Only report real printer errors (code < 9000) to Creality Print.
    // Internal k2core heuristic codes (9000+) and warnings show up as "Unknown error".
    let f = active
        .iter()
        .rev()
        .find(|f| f.severity != "warning" && f.code < 9000)?;
    let key = if f.code >= 2000 { f.code - 2000 } else { f.code };
    Some(json!({
        "errcode": f.code,
        "key": key,
        "value": if f.raw_msg.is_empty() { f.message.clone() } else { format!("{} ({})", f.message, f.raw_msg) },
    }))
}

#[allow(dead_code)]
fn _unused_gcode_read() {
    let _ = read_start;
    let _ = CODE_START_CHECK;
}

#[cfg(test)]
mod tests {
    use super::*;
    use k2_proto::faults::FaultRecord;

    fn mk_fault(code: i32, severity: &str, msg: &str) -> FaultRecord {
        FaultRecord {
            id: "f-1".into(),
            time: "2026-12-21T00:00:00Z".into(),
            code,
            key: String::new(),
            source: "k2core".into(),
            severity: severity.into(),
            message: msg.into(),
            raw_msg: String::new(),
            values: Vec::new(),
            printing: true,
            action: String::new(),
            acknowledged: false,
        }
    }

    #[test]
    fn format_dev_fault_skips_warnings_and_internal_codes() {
        let only_warnings = vec![
            mk_fault(9020, "warning", "feed watchdog"),
            mk_fault(9002, "error", "runout"),
        ];
        assert!(format_dev_fault(&only_warnings).is_none());

        let mixed = vec![
            mk_fault(2061, "error", "Unknown command"),
            mk_fault(9020, "warning", "feed watchdog"),
            mk_fault(9002, "error", "runout"),
        ];
        let out = format_dev_fault(&mixed).expect("expected 2061 error");
        assert_eq!(out["errcode"], 2061);
        assert_eq!(out["key"], 61);
        assert_eq!(out["value"], "Unknown command");
    }
}
