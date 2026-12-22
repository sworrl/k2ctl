use std::collections::HashMap;
use std::future::Future;
use std::net::{IpAddr, SocketAddr};
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use axum::extract::ws::{Message, WebSocket};
use axum::extract::{
    ConnectInfo, DefaultBodyLimit, FromRequest, Multipart, Path as AxumPath, Query, State,
    WebSocketUpgrade,
};
use axum::http::{header, Request, StatusCode};
use axum::response::IntoResponse;
use axum::routing::{get, post};
use axum::{body::Body, Json, Router};
use futures_util::{SinkExt, StreamExt};
use k2_proto::cfs::{generic_name, parse_slot, CfsView};
use k2_proto::devsock_types::{parse_modify_material, ModifyMaterialMsg};
use k2_proto::printer::{as_float, as_string, PrinterSnapshot};
use serde::Deserialize;
use serde_json::{json, Value};
use tokio::io::AsyncWriteExt;
use tokio::sync::broadcast;

use crate::config::{DevSockConfig, PrintConfig};
use crate::sysinfo::{disk_usage, hostname};

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;

pub trait DevBackend: Send + Sync {
    fn snapshot(&self) -> PrinterSnapshot;
    fn prep_json(&self) -> Option<Value>;
    fn active_fault_json(&self) -> Option<Value>;
    fn script(&self, gcode: String) -> BoxFuture<'static, Result<()>>;
    fn moonraker_call(&self, method: String, params: Option<Value>) -> BoxFuture<'static, Result<Value>>;
    fn print_cancel(&self) -> BoxFuture<'static, Result<Value>>;
    fn print_resume(&self) -> BoxFuture<'static, Result<Value>>;
    fn modify_material(
        &self,
        box_id: i32,
        slot: char,
        material: String,
        color: String,
    ) -> BoxFuture<'static, Result<()>>;
    fn cfs_action(&self, box_id: i32, slot: char, action: String) -> BoxFuture<'static, Result<()>>;
    fn light(&self, level: f64, ramp_ms: Option<u64>);
    fn confirm(&self, action: String, from: String, job: BoxFuture<'static, Result<()>>) -> BoxFuture<'static, Result<()>>;
    fn start_print(
        &self,
        filename: String,
        slot_map: HashMap<String, String>,
        from: String,
    ) -> BoxFuture<'static, Result<()>>;
    fn identity(&self) -> (String, String);
}

#[derive(Clone)]
pub struct DevServer {
    cfg: DevSockConfig,
    print_cfg: PrintConfig,
    gcodes: String,
    backend: Arc<dyn DevBackend>,
    tx: broadcast::Sender<String>,
    color_matches: Arc<Mutex<HashMap<String, (HashMap<String, String>, Instant)>>>,
}

const REFUSED_SET: &[&str] = &[
    "gcodeCmd",
    "setPrinterCfg",
    "restartKlipper",
    "restartFirmware",
    "resetSystem",
    "linuxUpgrade",
    "mcuUpgrade",
    "exportLog",
];

impl DevServer {
    pub fn new(
        cfg: DevSockConfig,
        print_cfg: PrintConfig,
        gcodes: String,
        backend: Arc<dyn DevBackend>,
    ) -> Arc<Self> {
        let (tx, _) = broadcast::channel(64);
        Arc::new(Self {
            cfg,
            print_cfg,
            gcodes,
            backend,
            tx,
            color_matches: Arc::new(Mutex::new(HashMap::new())),
        })
    }

    pub async fn run(self: Arc<Self>, mut shutdown: tokio::sync::watch::Receiver<bool>) {
        if !self.cfg.enabled {
            return;
        }
        let me_push = Arc::clone(&self);
        let mut sd_push = shutdown.clone();
        tokio::spawn(async move {
            let mut last = Value::Null;
            let mut last_send = Instant::now();
            loop {
                tokio::select! {
                    _ = tokio::time::sleep(Duration::from_secs(1)) => {}
                    _ = sd_push.changed() => return,
                }
                let st = me_push.build_state();
                if st != last {
                    last = st.clone();
                    last_send = Instant::now();
                    let _ = me_push.tx.send(st.to_string());
                } else if last_send.elapsed() >= Duration::from_secs(10) {
                    last_send = Instant::now();
                    let ka = json!({
                        "nozzleTemp": st["nozzleTemp"],
                        "bedTemp0": st["bedTemp0"],
                        "printLeftTime": st["printLeftTime"],
                    });
                    let _ = me_push.tx.send(ka.to_string());
                }
            }
        });

        let ws_addr: SocketAddr = format!("{}:{}", self.cfg.bind, self.cfg.ws_port)
            .parse()
            .unwrap_or_else(|_| "0.0.0.0:9999".parse().unwrap());
        let http_addr: SocketAddr = format!("{}:{}", self.cfg.bind, self.cfg.http_port)
            .parse()
            .unwrap_or_else(|_| "0.0.0.0:80".parse().unwrap());

        let ws_router = Router::new()
            .route("/", get(ws_upgrade))
            .route("/ws", get(ws_upgrade))
            .with_state(Arc::clone(&self));

        let http_router = Arc::clone(&self).http_router();

        let ws_srv = tokio::spawn(async move {
            match tokio::net::TcpListener::bind(ws_addr).await {
                Ok(listener) => {
                    tracing::info!("devsock ws listening on {ws_addr}");
                    let _ = axum::serve(
                        listener,
                        ws_router.into_make_service_with_connect_info::<SocketAddr>(),
                    )
                    .await;
                }
                Err(e) => tracing::warn!("devsock ws bind {ws_addr}: {e}"),
            }
        });

        let http_srv = tokio::spawn(async move {
            match tokio::net::TcpListener::bind(http_addr).await {
                Ok(listener) => {
                    tracing::info!("devsock http listening on {http_addr}");
                    let _ = axum::serve(
                        listener,
                        http_router.into_make_service_with_connect_info::<SocketAddr>(),
                    )
                    .await;
                }
                Err(e) => tracing::warn!("devsock http bind {http_addr}: {e}"),
            }
        });

        let _ = shutdown.changed().await;
        ws_srv.abort();
        http_srv.abort();
    }

    pub fn http_router(self: Arc<Self>) -> Router {
        Router::new()
            .route("/info", get(http_info))
            .route("/upload", post(http_upload).layer(DefaultBodyLimit::disable()))
            .route(
                "/upload/*name",
                post(http_upload_named).layer(DefaultBodyLimit::disable()),
            )
            .route("/downloads/gcode/*path", get(http_dl_gcode))
            .route("/downloads/humbnail/*path", get(http_dl_thumb))
            .with_state(self)
    }

    fn allowed_ip(&self, ip: IpAddr) -> bool {
        if !self.cfg.lan_only {
            return true;
        }
        match ip {
            IpAddr::V4(v4) => {
                v4.is_loopback() || v4.is_private() || v4.is_link_local()
            }
            IpAddr::V6(v6) => v6.is_loopback(),
        }
    }

    pub fn build_state(&self) -> Value {
        let sn = self.backend.snapshot();
        let host = hostname();
        let mut ps = sn.print_state().to_string();
        let mut filename = sn.filename().to_string();
        let mut progress = job_progress(&sn);
        let mut elapsed = sn.num("print_stats", "print_duration");
        let mut left = 0.0;
        let mut self_test_step = 0;

        if let Some(prep) = self.backend.prep_json() {
            if prep.get("running").and_then(|v| v.as_bool()) == Some(true)
                && ps != "printing"
                && ps != "paused"
            {
                ps = "printing".into();
                if let Some(fn_s) = prep.get("filename").and_then(|v| v.as_str()) {
                    if !fn_s.is_empty() {
                        filename = fn_s.to_string();
                    }
                }
                progress = 0.0;
                elapsed = prep.get("elapsed").and_then(|v| v.as_f64()).unwrap_or(0.0);
                let stage = prep.get("stage").and_then(|v| v.as_str()).unwrap_or("");
                self_test_step = match stage {
                    "cfs_enable" | "cfs_map" | "load_slot" => 7,
                    "platform_check" => 15,
                    "nozzle_clean" => 3,
                    "bed_mesh" => 5,
                    "pressure_advance" => 20,
                    "" => 0,
                    _ => 2,
                };
            }
        } else if ps == "printing" || ps == "paused" {
            let est = slicer_estimate(&sn);
            left = if est > 0.0 {
                if progress < 0.01 {
                    est
                } else {
                    (1.0 - progress) * ((1.0 - progress) * est + elapsed)
                }
            } else if progress > 0.01 && elapsed > 60.0 {
                elapsed / progress - elapsed
            } else {
                0.0
            };
        }

        let pos_str = sn
            .get("toolhead", "position")
            .and_then(|v| v.as_array())
            .filter(|a| a.len() >= 3)
            .map(|a| {
                let x = as_float(Some(&a[0])).unwrap_or(0.0);
                let y = as_float(Some(&a[1])).unwrap_or(0.0);
                let z = as_float(Some(&a[2])).unwrap_or(0.0);
                format!("X:{x:.2} Y:{y:.2} Z:{z:.2}")
            })
            .unwrap_or_default();

        let (mut layer, mut total) = (0i64, 0i64);
        if let Some(info) = sn.get("print_stats", "info").and_then(|v| v.as_object()) {
            layer = as_float(info.get("current_layer")).unwrap_or(0.0) as i64;
            total = as_float(info.get("total_layer")).unwrap_or(0.0) as i64;
        }
        if layer == 0 {
            layer = sn.num("virtual_sdcard", "layer") as i64;
        }
        if total == 0 {
            total = sn.num("virtual_sdcard", "layer_count") as i64;
        }
        if self_test_step > 0 {
            layer = 0;
            total = 0;
        }

        let err = self
            .backend
            .active_fault_json()
            .unwrap_or_else(|| json!({"errcode": 0, "key": 0, "value": ""}));

        let fan_pct = |pin: &str| -> i64 { (sn.num(pin, "value") * 100.0).round() as i64 };
        let m_pct = fan_pct("output_pin fan0");
        let c_pct = fan_pct("output_pin fan1");
        let a_pct = fan_pct("output_pin fan2");

        let mut target_box = sn.num("heater_generic chamber_heater", "target") as i64;
        if target_box == 0 {
            target_box = sn.num("temperature_fan chamber_fan", "target") as i64;
        }

        json!({
            "state": device_state(&ps),
            "deviceState": if ps == "printing" || ps == "paused" { 1 } else { 0 },
            "selfTestStep": self_test_step,
            "printFileName": filename,
            "printProgress": (progress * 100.0).round() as i64,
            "printJobTime": elapsed as i64,
            "printLeftTime": left as i64,
            "layer": layer,
            "TotalLayer": total,
            "nozzleTemp": format!("{:.6}", sn.num("extruder", "temperature")),
            "targetNozzleTemp": sn.num("extruder", "target") as i64,
            "maxNozzleTemp": self.print_cfg.max_extruder_c as i64,
            "bedTemp0": format!("{:.6}", sn.num("heater_bed", "temperature")),
            "targetBedTemp0": sn.num("heater_bed", "target") as i64,
            "maxBedTemp": self.print_cfg.max_bed_c as i64,
            "boxTemp": sn.num("temperature_sensor chamber_temp", "temperature").round() as i64,
            "targetBoxTemp": target_box,
            "maxBoxTemp": self.print_cfg.max_chamber_c as i64,
            "lightSw": if sn.num("output_pin LED", "value") > 0.0 { 1 } else { 0 },
            "curFeedratePct": (nz(sn.num("gcode_move", "speed_factor"), 1.0) * 100.0).round() as i64,
            "curFlowratePct": (nz(sn.num("gcode_move", "extrude_factor"), 1.0) * 100.0).round() as i64,
            "curPosition": pos_str,
            "cfsConnect": if sn.str("box", "state") == "connect" { 1 } else { 0 },
            "model": "F021",
            "modelVersion": model_version_string(),
            "hostname": host,
            "webrtcSupport": 1,
            "err": err,
            "modelFanPct": m_pct,
            "fan": if m_pct > 0 { 1 } else { 0 },
            "caseFanPct": c_pct,
            "fanCase": if c_pct > 0 { 1 } else { 0 },
            "auxiliaryFanPct": a_pct,
            "fanAuxiliary": if a_pct > 0 { 1 } else { 0 },
            "boxsInfo": boxs_info(&sn),
        })
    }

    async fn handle_ws_msg(&self, from: &str, text: &str, tx_direct: &tokio::sync::mpsc::UnboundedSender<String>) {
        let Ok(v) = serde_json::from_str::<Value>(text) else {
            return;
        };
        let method = v.get("method").and_then(|x| x.as_str()).unwrap_or("");
        let Some(params) = v.get("params").and_then(|x| x.as_object()) else {
            return;
        };
        for (key, val) in params {
            match method {
                "get" => {
                    if let Some(reply) = self.handle_get(key).await {
                        let _ = tx_direct.send(reply.to_string());
                    }
                }
                "set" => {
                    if let Err(e) = self.handle_set(from, key, val).await {
                        tracing::warn!("devsock set {key} from {from} refused: {e}");
                    }
                }
                _ => return,
            }
        }
    }

    async fn handle_get(&self, key: &str) -> Option<Value> {
        let sn = self.backend.snapshot();
        match key {
            "reqPrintObjects" => {
                let cur = sn.str("exclude_object", "current_object");
                let ex = serde_json::to_string(
                    sn.get("exclude_object", "excluded_objects").unwrap_or(&json!([])),
                )
                .unwrap_or_else(|_| "[]".into());
                let objs = serde_json::to_string(
                    sn.get("exclude_object", "objects").unwrap_or(&json!([])),
                )
                .unwrap_or_else(|_| "[]".into());
                Some(json!({"current_object": cur, "excluded_objects": ex, "objects": objs}))
            }
            "diskTotalSize" | "diskUsedSize" => {
                let d = disk_usage(&self.gcodes);
                Some(json!({
                    "diskTotalSize": d.total_mb as f64,
                    "diskUsedSize": (d.total_mb.saturating_sub(d.free_mb)) as f64
                }))
            }
            "materialBinStatus" => Some(json!({"materialBinStatus": []})),
            "boxConfig" => {
                let refill = as_float(sn.get("box", "auto_refill")).unwrap_or(0.0) as i64;
                Some(json!({
                    "boxConfig": {
                        "autoRefill": refill,
                        "cAutoFeed": 0,
                        "cSelfTest": 0,
                        "cAutoUpdateFilament": 0
                    }
                }))
            }
            "boxsInfo" => Some(json!({"boxsInfo": boxs_info(&sn)})),
            "reqHistory" => self.history().await,
            "reqGcodeFile" | "reqGcodeList" => self.files().await,
            "reqElapseVideoList" => Some(json!({"elapseVideoList": []})),
            "reqMaterials" => load_materials_db(),
            "getToken" => Some(json!({"videoToken": ""})),
            _ => None,
        }
    }

    async fn handle_set(&self, from: &str, key: &str, val: &Value) -> Result<()> {
        if REFUSED_SET.contains(&key) {
            bail!("never allowed");
        }
        let origin = format!("devsock {from}");
        match key {
            "lightSw" => {
                let (lvl, ramp) = parse_light_val(val)?;
                self.backend.light(lvl, ramp);
                Ok(())
            }
            "fan" | "fanCase" | "fanAuxiliary" => {
                let v = as_float(Some(val)).ok_or_else(|| anyhow::anyhow!("bad fan value"))? as i64;
                let idx = match key {
                    "fan" => 0,
                    "fanCase" => 1,
                    _ => 2,
                };
                if v > 0 {
                    self.backend.script(format!("M106 P{idx} S255")).await
                } else {
                    self.backend.script(format!("M107 P{idx}")).await
                }
            }
            "nozzleTempControl" | "bedTempControl" | "boxTempControl" => {
                let v = temp_control_val(val)?;
                let (cmd, lim) = match key {
                    "bedTempControl" => ("M140", self.print_cfg.max_bed_c),
                    "boxTempControl" => ("M141", self.print_cfg.max_chamber_c),
                    _ => ("M104", self.print_cfg.max_extruder_c),
                };
                if (v as f64) > lim {
                    bail!("{v} C is above the {lim:.0} C limit");
                }
                self.backend.script(format!("{cmd} S{v}")).await
            }
            "setFeedratePct" => {
                let v = as_float(Some(val)).ok_or_else(|| anyhow::anyhow!("bad feedrate"))? as i64;
                if !(10..=200).contains(&v) {
                    bail!("feedrate {v}% out of 10..200 range");
                }
                self.backend.script(format!("M220 S{v}")).await
            }
            "modifyMaterial" => {
                let msg: ModifyMaterialMsg = serde_json::from_value(val.clone())?;
                let (box_id, slot, material, color) =
                    parse_modify_material(&msg).map_err(|e| anyhow::anyhow!("{e}"))?;
                self.backend
                    .modify_material(box_id, slot, material, color)
                    .await
            }
            "feedInOrOut" => {
                let box_id = val.get("boxId").and_then(|v| v.as_i64()).ok_or_else(|| anyhow::anyhow!("boxId missing"))? as i32;
                let is_feed = val.get("isFeed").and_then(|v| v.as_i64()).ok_or_else(|| anyhow::anyhow!("isFeed missing"))?;
                let mut slot = '\0';
                if box_id > 0 {
                    let mid = val.get("materialId").and_then(|v| v.as_i64()).unwrap_or(-1);
                    if !(0..=3).contains(&mid) {
                        bail!("materialId must be 0..3");
                    }
                    slot = ['A', 'B', 'C', 'D'][mid as usize];
                }
                let action = if is_feed != 0 { "load" } else { "unload" };
                self.backend.cfs_action(box_id, slot, action.into()).await
            }
            "refreshBox" => {
                let box_id = val.get("boxId").and_then(|v| v.as_i64()).ok_or_else(|| anyhow::anyhow!("boxId missing"))? as i32;
                let slot = val
                    .get("materialId")
                    .and_then(|v| v.as_i64())
                    .filter(|m| (0..=3).contains(m))
                    .map(|m| ['A', 'B', 'C', 'D'][m as usize])
                    .unwrap_or('\0');
                self.backend.cfs_action(box_id, slot, "refresh".into()).await
            }
            "pause" => {
                let v = as_float(Some(val)).ok_or_else(|| anyhow::anyhow!("bad pause val"))? as i64;
                let backend = Arc::clone(&self.backend);
                if v == 1 {
                    self.backend
                        .confirm(
                            "pause".into(),
                            origin,
                            Box::pin(async move {
                                backend
                                    .moonraker_call("printer.print.pause".into(), None)
                                    .await
                                    .map(|_| ())
                            }),
                        )
                        .await
                } else {
                    self.backend
                        .confirm(
                            "resume".into(),
                            origin,
                            Box::pin(async move { backend.print_resume().await.map(|_| ()) }),
                        )
                        .await
                }
            }
            "stop" => {
                let v = as_float(Some(val)).ok_or_else(|| anyhow::anyhow!("bad stop val"))? as i64;
                if v != 1 {
                    bail!("stop value {v} not understood");
                }
                let backend = Arc::clone(&self.backend);
                self.backend
                    .confirm(
                        "cancel".into(),
                        origin,
                        Box::pin(async move { backend.print_cancel().await.map(|_| ()) }),
                    )
                    .await
            }
            "enableSelfTest" => Ok(()),
            "colorMatch" => {
                let path = val.get("path").and_then(|v| v.as_str()).unwrap_or("");
                let name = gcode_name(&self.gcodes, path)
                    .ok_or_else(|| anyhow::anyhow!("colorMatch path {path:?} invalid"))?;
                let mut slots = HashMap::new();
                if let Some(arr) = val.get("list").and_then(|v| v.as_array()) {
                    for e in arr {
                        let id = e
                            .get("id")
                            .and_then(|v| v.as_str())
                            .unwrap_or("")
                            .trim()
                            .to_ascii_uppercase();
                        let b: Vec<u8> = id.bytes().collect();
                        if b.len() == 3
                            && b[0] == b'T'
                            && (b'1'..=b'4').contains(&b[1])
                            && (b'A'..=b'D').contains(&b[2])
                        {
                            let box_id = e.get("boxId").and_then(|v| v.as_i64()).unwrap_or(0);
                            let mid = e.get("materialId").and_then(|v| v.as_i64()).unwrap_or(-1);
                            if (1..=4).contains(&box_id) && (0..=3).contains(&mid) {
                                let tool = ((b[1] - b'1') as i32) * 4 + ((b[2] - b'A') as i32);
                                let letter = (b'A' + (mid as u8)) as char;
                                slots.insert(format!("T{tool}"), format!("T{box_id}{letter}"));
                            }
                        }
                    }
                }
                self.color_matches
                    .lock()
                    .unwrap()
                    .insert(name, (slots, Instant::now()));
                Ok(())
            }
            "multiColorPrint" => {
                let g = val.get("gcode").and_then(|v| v.as_str()).unwrap_or("");
                self.start_print_cmd(from, g).await
            }
            "opGcodeFile" => {
                let op = val.as_str().unwrap_or("");
                let rest = op
                    .strip_prefix("printprt:")
                    .ok_or_else(|| anyhow::anyhow!("opGcodeFile {op:?}: only printprt: is supported"))?;
                self.start_print_cmd(from, rest).await
            }
            _ => bail!("not in safe set"),
        }
    }

    async fn start_print_cmd(&self, from: &str, p: &str) -> Result<()> {
        if !self.cfg.allow_print_start {
            bail!("print start over the device socket is off");
        }
        let name = gcode_name(&self.gcodes, p)
            .ok_or_else(|| anyhow::anyhow!("print {p:?}: not a file in {}", self.gcodes))?;
        let slot_map = {
            let mut g = self.color_matches.lock().unwrap();
            if let Some((map, at)) = g.remove(&name) {
                if at.elapsed() < Duration::from_secs(600) {
                    map
                } else {
                    HashMap::new()
                }
            } else {
                HashMap::new()
            }
        };
        self.backend
            .start_print(name, slot_map, format!("devsock {from}"))
            .await
    }

    async fn history(&self) -> Option<Value> {
        let hist = self
            .backend
            .moonraker_call(
                "server.history.list".into(),
                Some(json!({"limit": 50, "order": "desc"})),
            )
            .await
            .ok()?;
        let totals = self
            .backend
            .moonraker_call("server.history.totals".into(), None)
            .await
            .ok()
            .unwrap_or_else(|| json!({}));

        let jobs = hist.get("jobs").and_then(|v| v.as_array())?;
        let list: Vec<Value> = jobs
            .iter()
            .enumerate()
            .map(|(i, j)| {
                let filename = j.get("filename").and_then(|v| v.as_str()).unwrap_or("");
                let status = j.get("status").and_then(|v| v.as_str()).unwrap_or("");
                let finish = if status == "completed" { 1 } else { 0 };
                let start = j.get("start_time").and_then(|v| v.as_f64()).unwrap_or(0.0) as i64;
                let dur = j.get("print_duration").and_then(|v| v.as_f64()).unwrap_or(0.0) as i64;
                let used = j.get("filament_used").and_then(|v| v.as_f64()).unwrap_or(0.0);
                let base = Path::new(filename)
                    .file_stem()
                    .and_then(|s| s.to_str())
                    .unwrap_or("");
                json!({
                    "id": i + 1,
                    "filename": filename,
                    "size": 0,
                    "ctime": start,
                    "starttime": start,
                    "startway": 0,
                    "usagetime": dur,
                    "usagematerial": used,
                    "printfinish": finish,
                    "thumbnail": format!("/mnt/UDISK/creality/local_gcode/humbnail/{base}.png"),
                    "filemd5": "",
                    "ismulticolor": 0,
                    "iswaitbedsteady": 0,
                })
            })
            .collect();

        let jt = &totals["job_totals"];
        Some(json!({
            "totalJob": jt.get("total_jobs").and_then(|v| v.as_f64()).unwrap_or(0.0) as i64,
            "totalUsageTime": jt.get("total_print_time").and_then(|v| v.as_f64()).unwrap_or(0.0) as i64,
            "totalUsageMaterial": jt.get("total_filament_used").and_then(|v| v.as_f64()).unwrap_or(0.0),
            "historyList": list,
        }))
    }

    async fn files(&self) -> Option<Value> {
        let res = self
            .backend
            .moonraker_call("server.files.list".into(), Some(json!({"root": "gcodes"})))
            .await
            .ok()?;
        let mut arr = res.as_array()?.clone();
        arr.sort_by(|a, b| {
            let ma = a.get("modified").and_then(|v| v.as_f64()).unwrap_or(0.0);
            let mb = b.get("modified").and_then(|v| v.as_f64()).unwrap_or(0.0);
            mb.partial_cmp(&ma).unwrap_or(std::cmp::Ordering::Equal)
        });
        let list: Vec<Value> = arr
            .into_iter()
            .filter_map(|f| {
                let raw = f.get("path").and_then(|v| v.as_str())?;
                let name = safe_name(raw)?;
                let base = Path::new(&name)
                    .file_stem()
                    .and_then(|s| s.to_str())
                    .unwrap_or("");
                let full_path = Path::new(&self.gcodes).join(&name);
                let size = f.get("size").and_then(|v| v.as_i64()).unwrap_or(0);
                let modified = f.get("modified").and_then(|v| v.as_f64()).unwrap_or(0.0) as i64;
                Some(json!({
                    "name": name,
                    "path": full_path.to_string_lossy(),
                    "type": 1,
                    "custom_types": 1,
                    "file_size": size,
                    "create_time": modified,
                    "thumbnail": format!("/mnt/UDISK/creality/local_gcode/humbnail/{base}.png"),
                    "preview": format!("/mnt/UDISK/creality/local_gcode/original/{base}.png"),
                }))
            })
            .collect();
        Some(json!({"retGcodeFileInfo2": list}))
    }
}

async fn ws_upgrade(
    ws: WebSocketUpgrade,
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(srv): State<Arc<DevServer>>,
) -> impl IntoResponse {
    if !srv.allowed_ip(addr.ip()) {
        return StatusCode::FORBIDDEN.into_response();
    }
    let from = addr.ip().to_string();
    ws.on_upgrade(move |socket| handle_ws_conn(srv, from, socket))
}

async fn handle_ws_conn(srv: Arc<DevServer>, from: String, socket: WebSocket) {
    let (mut sender, mut receiver) = socket.split();
    let (tx_direct, mut rx_direct) = tokio::sync::mpsc::unbounded_channel::<String>();
    let mut rx_bcast = srv.tx.subscribe();

    // Send initial state snapshot on connect
    let init = srv.build_state();
    let _ = sender.send(Message::Text(init.to_string())).await;

    loop {
        tokio::select! {
            msg = receiver.next() => {
                match msg {
                    Some(Ok(Message::Text(txt))) => {
                        srv.handle_ws_msg(&from, &txt, &tx_direct).await;
                    }
                    Some(Ok(Message::Close(_))) | None => break,
                    _ => {}
                }
            }
            Some(line) = rx_direct.recv() => {
                if sender.send(Message::Text(line)).await.is_err() {
                    break;
                }
            }
            Ok(line) = rx_bcast.recv() => {
                if sender.send(Message::Text(line)).await.is_err() {
                    break;
                }
            }
        }
    }
}

fn model_version_string() -> String {
    static VER: std::sync::OnceLock<String> = std::sync::OnceLock::new();
    VER.get_or_init(|| {
        let fw = std::process::Command::new("fw_printenv")
            .args(["-n", "version"])
            .output()
            .ok()
            .filter(|o| o.status.success())
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "1.1.8.3".into());
        format!("printer hw ver:;printer sw ver:;DWIN hw ver:CR0CN200400C10;DWIN sw ver:{fw};")
    })
    .clone()
}

async fn http_info(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(srv): State<Arc<DevServer>>,
) -> impl IntoResponse {
    if !srv.allowed_ip(addr.ip()) {
        return (StatusCode::FORBIDDEN, Json(json!({"error": "forbidden"}))).into_response();
    }
    let (sn, mac) = if srv.cfg.expose_identity {
        srv.backend.identity()
    } else {
        ("OPENK2".into(), "00:00:00:00:00:00".into())
    };
    Json(json!({
        "model": "F021",
        "modelVersion": model_version_string(),
        "version": "1.0.0",
        "videoPort": 8000,
        "wssPort": srv.cfg.ws_port,
        "hostname": hostname(),
        "sn": sn,
        "mac": mac,
        "webrtcSupport": 1,
    }))
    .into_response()
}

#[derive(Deserialize)]
struct UploadQuery {
    filename: Option<String>,
}

async fn http_upload(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(srv): State<Arc<DevServer>>,
    Query(q): Query<UploadQuery>,
    req: Request<Body>,
) -> impl IntoResponse {
    handle_upload(srv, addr.ip(), q.filename.as_deref(), req).await
}

async fn http_upload_named(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(srv): State<Arc<DevServer>>,
    AxumPath(name): AxumPath<String>,
    req: Request<Body>,
) -> impl IntoResponse {
    handle_upload(srv, addr.ip(), Some(name.as_str()), req).await
}

async fn handle_upload(
    srv: Arc<DevServer>,
    ip: IpAddr,
    preferred_name: Option<&str>,
    req: Request<Body>,
) -> axum::response::Response {
    if !srv.allowed_ip(ip) || !srv.cfg.allow_upload {
        return (StatusCode::FORBIDDEN, Json(json!({"error": "upload disabled"}))).into_response();
    }
    let content_type = req
        .headers()
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_string();

    if content_type
        .to_ascii_lowercase()
        .starts_with("multipart/form-data")
    {
        let mut mp = match Multipart::from_request(req, &srv).await {
            Ok(m) => m,
            Err(e) => {
                tracing::warn!("devsock upload from {ip} invalid multipart ({content_type}): {e}");
                return (
                    StatusCode::BAD_REQUEST,
                    Json(json!({"error": format!("invalid multipart body: {e}")})),
                )
                    .into_response();
            }
        };
        loop {
            let mut field = match mp.next_field().await {
                Ok(Some(f)) => f,
                Ok(None) => break,
                Err(e) => {
                    tracing::warn!("devsock upload from {ip} next_field error: {e}");
                    return (
                        StatusCode::BAD_REQUEST,
                        Json(json!({"error": format!("multipart field error: {e}")})),
                    )
                        .into_response();
                }
            };
            let field_fname = field.file_name().map(str::to_string);
            let is_file_field = field_fname.is_some()
                || (preferred_name.is_some() && field.name() == Some("file"));
            if !is_file_field {
                continue;
            }
            let Some(raw_name) = preferred_name
                .filter(|s| !s.trim().is_empty())
                .or(field_fname.as_deref())
            else {
                continue;
            };
            let Some(name) = safe_name(raw_name) else {
                return (StatusCode::BAD_REQUEST, Json(json!({"error": "bad filename"})))
                    .into_response();
            };
            let dest = PathBuf::from(&srv.gcodes).join(&name);
            let tmp = dest.with_extension("gcode.tmp");
            let Ok(mut f) = tokio::fs::File::create(&tmp).await else {
                return (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({"error": "create failed"})),
                )
                    .into_response();
            };
            let mut written: u64 = 0;
            loop {
                match field.chunk().await {
                    Ok(Some(bytes)) => {
                        if f.write_all(&bytes).await.is_err() {
                            let _ = tokio::fs::remove_file(&tmp).await;
                            return (
                                StatusCode::INTERNAL_SERVER_ERROR,
                                Json(json!({"error": "write failed"})),
                            )
                                .into_response();
                        }
                        written += bytes.len() as u64;
                    }
                    Ok(None) => break,
                    Err(e) => {
                        tracing::warn!(
                            "devsock upload from {ip} chunk error on {name} after {written} bytes: {e}"
                        );
                        let _ = tokio::fs::remove_file(&tmp).await;
                        return (
                            StatusCode::BAD_REQUEST,
                            Json(json!({"error": format!("multipart stream error: {e}")})),
                        )
                            .into_response();
                    }
                }
            }
            let _ = f.flush().await;
            drop(f);
            if tokio::fs::rename(&tmp, &dest).await.is_err() {
                return (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({"error": "rename failed"})),
                )
                    .into_response();
            }
            tracing::info!("devsock upload ok: {name} ({written} bytes) from {ip}");
            return Json(json!({"ok": true, "filename": name})).into_response();
        }
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({"error": "no file part in multipart upload"})),
        )
            .into_response();
    }

    let raw_name = preferred_name.unwrap_or("upload.gcode");
    let Some(name) = safe_name(raw_name) else {
        return (StatusCode::BAD_REQUEST, Json(json!({"error": "bad filename"}))).into_response();
    };
    let dest = PathBuf::from(&srv.gcodes).join(&name);
    let tmp = dest.with_extension("gcode.tmp");
    let Ok(mut f) = tokio::fs::File::create(&tmp).await else {
        return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "create failed"}))).into_response();
    };
    let mut written: u64 = 0;
    let mut stream = req.into_body().into_data_stream();
    while let Some(chunk) = stream.next().await {
        let bytes = match chunk {
            Ok(b) => b,
            Err(e) => {
                tracing::warn!(
                    "devsock upload from {ip} raw stream error on {name} after {written} bytes: {e}"
                );
                let _ = tokio::fs::remove_file(&tmp).await;
                return (StatusCode::BAD_REQUEST, Json(json!({"error": "stream error"}))).into_response();
            }
        };
        if f.write_all(&bytes).await.is_err() {
            let _ = tokio::fs::remove_file(&tmp).await;
            return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "write failed"}))).into_response();
        }
        written += bytes.len() as u64;
    }
    let _ = f.flush().await;
    drop(f);
    if tokio::fs::rename(&tmp, &dest).await.is_err() {
        return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "rename failed"}))).into_response();
    }
    tracing::info!("devsock upload ok: {name} ({written} bytes) from {ip}");
    Json(json!({"ok": true, "filename": name})).into_response()
}

async fn http_dl_gcode(
    State(srv): State<Arc<DevServer>>,
    AxumPath(path): AxumPath<String>,
) -> impl IntoResponse {
    let Some(name) = safe_name(&path) else {
        return StatusCode::BAD_REQUEST.into_response();
    };
    let full = Path::new(&srv.gcodes).join(name);
    match tokio::fs::read(&full).await {
        Ok(bytes) => (StatusCode::OK, bytes).into_response(),
        Err(_) => StatusCode::NOT_FOUND.into_response(),
    }
}

async fn http_dl_thumb(AxumPath(path): AxumPath<String>) -> impl IntoResponse {
    let Some(name) = safe_name(&path) else {
        return StatusCode::BAD_REQUEST.into_response();
    };
    let full = Path::new("/mnt/UDISK/creality/local_gcode/humbnail").join(name);
    match tokio::fs::read(&full).await {
        Ok(bytes) => (StatusCode::OK, bytes).into_response(),
        Err(_) => StatusCode::NOT_FOUND.into_response(),
    }
}

pub fn safe_name(raw: &str) -> Option<String> {
    let clean = Path::new(raw).file_name()?.to_str()?;
    if clean.is_empty() || clean == "." || clean == ".." || clean.contains(['\'', '"', '\n', '\r']) {
        return None;
    }
    Some(clean.to_string())
}

fn gcode_name(gcodes: &str, p: &str) -> Option<String> {
    let trimmed = p.trim();
    if trimmed.is_empty() {
        return None;
    }
    if trimmed.starts_with('/') {
        let prefix = format!("{}/", gcodes.trim_end_matches('/'));
        let rel = trimmed.strip_prefix(&prefix)?;
        safe_name(rel)
    } else {
        safe_name(trimmed)
    }
}

fn device_state(ps: &str) -> i32 {
    match ps {
        "printing" => 1,
        "paused" => 5,
        "complete" => 2,
        "error" => 3,
        "cancelled" => 4,
        _ => 0,
    }
}

fn job_progress(sn: &PrinterSnapshot) -> f64 {
    let m73 = sn.num("display_status", "progress");
    let bytes = sn.num("virtual_sdcard", "progress");
    if m73 > 0.0 && (bytes <= 0.0 || (m73 - bytes).abs() <= 0.2) {
        m73
    } else {
        bytes
    }
}

fn slicer_estimate(sn: &PrinterSnapshot) -> f64 {
    sn.get("virtual_sdcard", "cur_print_data")
        .and_then(|v| v.get("metadata"))
        .and_then(|v| as_float(v.get("estimated_time")))
        .unwrap_or(0.0)
}

fn nz(v: f64, def: f64) -> f64 {
    if v == 0.0 { def } else { v }
}

fn slot_ids(name: &str) -> Option<(u8, usize)> {
    let (unit, letter) = parse_slot(name)?;
    let mat = "ABCD".find(letter)?;
    Some((unit, mat))
}

fn format_material_entry(
    id: usize,
    vendor_raw: &str,
    typ: &str,
    code: &str,
    color_raw: &str,
    loaded: bool,
) -> Value {
    let rfid = if code.len() == 6 && code.starts_with('0') {
        &code[1..]
    } else {
        ""
    };
    let color = if color_raw.starts_with('#') && color_raw.len() == 7 {
        format!("#0{}", &color_raw[1..])
    } else {
        String::new()
    };
    let vendor = if vendor_raw == "-1" || vendor_raw == "None" {
        ""
    } else {
        vendor_raw
    };
    json!({
        "id": id,
        "vendor": vendor,
        "type": typ,
        "name": typ,
        "rfid": rfid,
        "color": color,
        "minTemp": 0,
        "maxTemp": 0,
        "pressure": 0,
        "percent": 0,
        "selected": 0,
        "editStatus": 0,
        "state": if loaded { 1 } else { 0 },
    })
}

fn boxs_info(sn: &PrinterSnapshot) -> Value {
    let view = CfsView::from_snapshot(sn);
    let mut boxes = Vec::new();
    if let Some(rack) = &view.rack {
        let code = rack.material_code.as_str();
        let loaded = !code.is_empty() && code != "-1" && code != "None";
        let typ = generic_name(code).unwrap_or("");
        boxes.push(json!({
            "id": 0,
            "type": 1,
            "materials": [format_material_entry(0, &rack.vendor, typ, code, &rack.color, loaded)],
        }));
    }
    for u in &view.units {
        if !u.connected {
            continue;
        }
        let mut mats = Vec::with_capacity(u.slots.len());
        for (i, sl) in u.slots.iter().enumerate() {
            let typ = if !sl.material_type.is_empty() {
                sl.material_type.as_str()
            } else {
                generic_name(&sl.material_code).unwrap_or("")
            };
            mats.push(format_material_entry(
                i,
                &sl.vendor,
                typ,
                &sl.material_code,
                &sl.color,
                sl.loaded,
            ));
        }
        boxes.push(json!({
            "id": u.id,
            "type": 0,
            "materialBoxName": format!("CFS{}", u.id),
            "sn": "",
            "temp": u.temp_c,
            "humidity": u.humidity,
            "state": 1,
            "materials": mats,
        }));
    }

    let mut logical: Vec<&String> = view.map.keys().collect();
    logical.sort();
    let mut color_match = Vec::new();
    for k in logical {
        if parse_slot(k).is_none() {
            continue;
        }
        if let Some((box_id, mat_id)) = view.map.get(k).and_then(|v| slot_ids(v)) {
            color_match.push(json!({
                "id": k,
                "boxId": box_id,
                "materialId": mat_id,
            }));
        }
    }

    let mut same_material = Vec::new();
    if let Some(rows) = sn.get("box", "same_material").and_then(|v| v.as_array()) {
        for r in rows {
            let Some(row) = r.as_array() else { continue };
            if row.len() < 4 {
                continue;
            }
            let mut slots = Vec::new();
            if let Some(names) = row[2].as_array() {
                for n in names {
                    let s = as_string(Some(n));
                    if let Some((box_id, mat_id)) = slot_ids(&s) {
                        slots.push(json!({
                            "boxId": box_id,
                            "materialId": mat_id,
                        }));
                    }
                }
            }
            same_material.push(json!([
                as_string(Some(&row[0])),
                as_string(Some(&row[1])),
                slots,
                as_string(Some(&row[3])),
            ]));
        }
    }

    json!({
        "enable": view.enable,
        "colorMatch": color_match,
        "same_material": same_material,
        "materialBoxs": boxes,
    })
}

fn load_materials_db() -> Option<Value> {
    let raw = std::fs::read_to_string("/etc/sysConfig/defData/material/F021_material_database.json").ok()?;
    let v: Value = serde_json::from_str(&raw).ok()?;
    Some(json!({"retMaterials": v["result"]["list"]}))
}

fn parse_light_val(v: &Value) -> Result<(f64, Option<u64>)> {
    if let Some(f) = as_float(Some(v)) {
        return Ok((if f > 0.0 { 1.0 } else { 0.0 }, None));
    }
    let level = as_float(v.get("level")).unwrap_or(1.0).clamp(0.0, 1.0);
    let off = as_float(v.get("on")).map(|x| x == 0.0).unwrap_or(false);
    let ramp = as_float(v.get("ramp_ms")).map(|x| (x as u64).min(10000));
    Ok((if off { 0.0 } else { level }, ramp))
}

fn temp_control_val(v: &Value) -> Result<i64> {
    if let Some(f) = as_float(Some(v)) {
        return Ok(f as i64);
    }
    if let Some(f) = as_float(v.get("val")) {
        return Ok(f as i64);
    }
    bail!("temperature value not understood: {v}")
}

#[cfg(test)]
mod tests {
    use super::*;
    use k2_proto::printer::StateStore;

    #[test]
    fn boxs_info_matches_creality_wire_format() {
        let store = StateStore::new();
        let data = json!({
            "filament_rack": {
                "material_type": "000001",
                "color_value": "0ffffff",
                "vender": "-1"
            },
            "box": {
                "state": "connect",
                "enable": 1,
                "auto_refill": 1,
                "map": { "T1A": "T1A", "T1B": "T1B", "T1C": "T1C", "T1D": "T1D" },
                "same_material": [["006001", "0ff1e1e", ["T1A"], "PETG"]],
                "T1": {
                    "state": "connect",
                    "temperature": 21.0,
                    "dry_and_humidity": 38.0,
                    "material_type": ["006001", "006002", "000003", "009001"],
                    "color_value": ["0ff1e1e", "03ddf57", "0e8eef5", "0ffffff"],
                    "vender": ["unknown", "unknown", "Generic", "unknown"],
                    "remain_len": ["0", "0", "0", "0"]
                },
                "T2": {
                    "state": "disconnect"
                }
            }
        });
        store.merge(data.as_object().unwrap());
        let out = boxs_info(&store.snapshot());
        assert_eq!(out["enable"], 1);
        let boxes = out["materialBoxs"].as_array().unwrap();
        assert_eq!(boxes.len(), 2); // rack (0) + connected CFS1 (1); disconnected CFS2 omitted
        assert_eq!(boxes[0]["id"], 0);
        assert_eq!(boxes[0]["type"], 1);
        assert_eq!(boxes[1]["id"], 1);
        assert_eq!(boxes[1]["type"], 0);
        assert_eq!(boxes[1]["materialBoxName"], "CFS1");
        assert_eq!(boxes[1]["state"], 1);
        let mats = boxes[1]["materials"].as_array().unwrap();
        assert_eq!(mats.len(), 4);
        assert_eq!(mats[0]["color"], "#0ff1e1e");
        assert_eq!(mats[0]["rfid"], "06001");
        assert_eq!(mats[0]["type"], "PETG");
        assert_eq!(mats[2]["color"], "#0e8eef5");
        assert_eq!(mats[2]["rfid"], "00003");
        assert_eq!(mats[2]["type"], "PETG");
        let cm = out["colorMatch"].as_array().unwrap();
        assert_eq!(cm.len(), 4);
        assert_eq!(cm[0], json!({"id": "T1A", "boxId": 1, "materialId": 0}));
    }

    struct DummyBackend;
    impl DevBackend for DummyBackend {
        fn snapshot(&self) -> PrinterSnapshot {
            StateStore::new().snapshot()
        }
        fn prep_json(&self) -> Option<Value> { None }
        fn active_fault_json(&self) -> Option<Value> { None }
        fn script(&self, _g: String) -> BoxFuture<'static, Result<()>> { Box::pin(async { Ok(()) }) }
        fn moonraker_call(&self, _m: String, _p: Option<Value>) -> BoxFuture<'static, Result<Value>> {
            Box::pin(async { Ok(Value::Null) })
        }
        fn print_cancel(&self) -> BoxFuture<'static, Result<Value>> { Box::pin(async { Ok(Value::Null) }) }
        fn print_resume(&self) -> BoxFuture<'static, Result<Value>> { Box::pin(async { Ok(Value::Null) }) }
        fn modify_material(&self, _b: i32, _s: char, _m: String, _c: String) -> BoxFuture<'static, Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn cfs_action(&self, _b: i32, _s: char, _a: String) -> BoxFuture<'static, Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn light(&self, _l: f64, _r: Option<u64>) {}
        fn confirm(&self, _a: String, _f: String, _j: BoxFuture<'static, Result<()>>) -> BoxFuture<'static, Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn start_print(&self, _f: String, _m: HashMap<String, String>, _from: String) -> BoxFuture<'static, Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn identity(&self) -> (String, String) { ("K2".into(), "0.2.0".into()) }
    }

    #[tokio::test]
    async fn multipart_upload_strips_boundary_and_headers() {
        let dir = std::env::temp_dir().join(format!("k2core-upload-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let cfg = DevSockConfig {
            allow_upload: true,
            ..Default::default()
        };
        let srv = DevServer::new(cfg, PrintConfig::default(), dir.to_string_lossy().into(), Arc::new(DummyBackend));
        let boundary = "------------------------78c1aeef8c07e3e4";
        let payload = format!(
            "--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"frame_test.gcode\"\r\nContent-Type: application/octet-stream\r\n\r\n; HEADER_BLOCK_START\nG28\n; gcode_lines = 2\n\r\n--{boundary}--\r\n"
        );
        let req = Request::builder()
            .method("POST")
            .uri("/upload")
            .header(
                header::CONTENT_TYPE,
                format!("multipart/form-data; boundary={boundary}"),
            )
            .body(Body::from(payload))
            .unwrap();
        let resp = handle_upload(srv, "192.168.13.50".parse().unwrap(), None, req).await;
        assert_eq!(resp.status(), StatusCode::OK);
        let saved = std::fs::read_to_string(dir.join("frame_test.gcode")).unwrap();
        assert!(saved.starts_with("; HEADER_BLOCK_START\n"), "got: {saved:?}");
        assert!(!saved.contains("Content-Disposition"), "got: {saved:?}");
        assert!(!saved.contains(boundary), "got: {saved:?}");
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn multipart_upload_exceeding_2mib_succeeds_through_router() {
        use tokio::io::AsyncReadExt;

        let dir = std::env::temp_dir().join(format!("k2core-big-upload-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let cfg = DevSockConfig {
            allow_upload: true,
            ..Default::default()
        };
        let srv = DevServer::new(
            cfg,
            PrintConfig::default(),
            dir.to_string_lossy().into(),
            Arc::new(DummyBackend),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let app = srv.http_router();
        let server_task = tokio::spawn(async move {
            let _ = axum::serve(
                listener,
                app.into_make_service_with_connect_info::<SocketAddr>(),
            )
            .await;
        });

        let prefix = b"; HEADER_BLOCK_START\n";
        let target_len = 3 * 1024 * 1024;
        let mut gcode = Vec::with_capacity(target_len);
        gcode.extend_from_slice(prefix);
        gcode.resize(target_len, b'G');

        let boundary = "------------------------1f7007941ee69c2e";
        let part_hdr = format!(
            "--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"big_frame.gcode\"\r\nContent-Type: application/octet-stream\r\n\r\n"
        );
        let part_end = format!("\r\n--{boundary}--\r\n");
        let content_len = part_hdr.len() + gcode.len() + part_end.len();

        let mut stream = tokio::net::TcpStream::connect(addr).await.unwrap();
        let http_hdr = format!(
            "POST /upload/big_frame.gcode HTTP/1.1\r\nHost: {addr}\r\nContent-Type: multipart/form-data; boundary={boundary}\r\nContent-Length: {content_len}\r\nConnection: close\r\n\r\n"
        );
        stream.write_all(http_hdr.as_bytes()).await.unwrap();
        stream.write_all(part_hdr.as_bytes()).await.unwrap();
        stream.write_all(&gcode).await.unwrap();
        stream.write_all(part_end.as_bytes()).await.unwrap();
        stream.flush().await.unwrap();

        let mut resp = Vec::new();
        stream.read_to_end(&mut resp).await.unwrap();
        let resp_str = String::from_utf8_lossy(&resp);
        assert!(
            resp_str.starts_with("HTTP/1.1 200 OK"),
            "unexpected response: {}",
            &resp_str[..resp_str.len().min(300)]
        );
        let saved = std::fs::read(dir.join("big_frame.gcode")).unwrap();
        assert_eq!(saved.len(), target_len);
        assert!(saved.starts_with(prefix));
        assert!(!saved.ends_with(b"--\r\n"));

        server_task.abort();
        let _ = std::fs::remove_dir_all(&dir);
    }
}
