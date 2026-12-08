use std::collections::HashMap;
use std::future::Future;
use std::net::{IpAddr, SocketAddr};
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use axum::extract::ws::{Message, WebSocket};
use axum::extract::{ConnectInfo, Path as AxumPath, Query, State, WebSocketUpgrade};
use axum::http::StatusCode;
use axum::response::IntoResponse;
use axum::routing::{get, post};
use axum::{body::Body, Json, Router};
use futures_util::{SinkExt, StreamExt};
use k2_proto::cfs::CfsView;
use k2_proto::devsock_types::{parse_modify_material, ModifyMaterialMsg};
use k2_proto::printer::{as_float, PrinterSnapshot};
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

        let http_router = Router::new()
            .route("/info", get(http_info))
            .route("/upload", post(http_upload))
            .route("/upload/{*name}", post(http_upload_named))
            .route("/downloads/gcode/{*path}", get(http_dl_gcode))
            .route("/downloads/humbnail/{*path}", get(http_dl_thumb))
            .with_state(Arc::clone(&self));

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
            "hostname": host,
            "webrtcSupport": 1,
            "err": err,
            "modelFanPct": m_pct,
            "fan": if m_pct > 0 { 1 } else { 0 },
            "caseFanPct": c_pct,
            "fanCase": if c_pct > 0 { 1 } else { 0 },
            "auxiliaryFanPct": a_pct,
            "fanAuxiliary": if a_pct > 0 { 1 } else { 0 },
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
        "model": "K2",
        "modelVersion": "CR-K2 Pro",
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
    body: Body,
) -> impl IntoResponse {
    let name = q.filename.unwrap_or_else(|| "upload.gcode".into());
    handle_upload(srv, addr.ip(), &name, body).await
}

async fn http_upload_named(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(srv): State<Arc<DevServer>>,
    AxumPath(name): AxumPath<String>,
    body: Body,
) -> impl IntoResponse {
    handle_upload(srv, addr.ip(), &name, body).await
}

async fn handle_upload(srv: Arc<DevServer>, ip: IpAddr, raw_name: &str, body: Body) -> axum::response::Response {
    if !srv.allowed_ip(ip) || !srv.cfg.allow_upload {
        return (StatusCode::FORBIDDEN, Json(json!({"error": "upload disabled"}))).into_response();
    }
    let Some(name) = safe_name(raw_name) else {
        return (StatusCode::BAD_REQUEST, Json(json!({"error": "bad filename"}))).into_response();
    };
    let dest = PathBuf::from(&srv.gcodes).join(&name);
    let tmp = dest.with_extension("gcode.tmp");
    let Ok(mut f) = tokio::fs::File::create(&tmp).await else {
        return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "create failed"}))).into_response();
    };
    let mut stream = body.into_data_stream();
    while let Some(chunk) = stream.next().await {
        let Ok(bytes) = chunk else {
            let _ = tokio::fs::remove_file(&tmp).await;
            return (StatusCode::BAD_REQUEST, Json(json!({"error": "stream error"}))).into_response();
        };
        if f.write_all(&bytes).await.is_err() {
            let _ = tokio::fs::remove_file(&tmp).await;
            return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "write failed"}))).into_response();
        }
    }
    let _ = f.flush().await;
    drop(f);
    if tokio::fs::rename(&tmp, &dest).await.is_err() {
        return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({"error": "rename failed"}))).into_response();
    }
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

fn boxs_info(sn: &PrinterSnapshot) -> Value {
    let view = CfsView::from_snapshot(sn);
    json!({
        "present": view.present,
        "enable": view.enable,
        "autoRefill": view.auto_refill,
        "map": view.map,
        "units": view.units,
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
