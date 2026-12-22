use std::collections::HashMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use chrono::Utc;
use futures_util::{SinkExt, StreamExt};
use serde::Serialize;
use serde_json::{json, Value};
use tokio::sync::{mpsc, oneshot, watch};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::Message;

use crate::timelapse::{job_name, TimelapseManager};

pub const METHOD_FRAME: &str = "k2cam_timelapse_frame";
pub const METHOD_START: &str = "k2cam_timelapse_start";
pub const METHOD_FINISH: &str = "k2cam_timelapse_finish";
pub const METHOD_CANCEL: &str = "k2cam_timelapse_cancel";
pub const METHOD_STATUS: &str = "k2cam_status";

const REMOTE_METHODS: &[&str] = &[METHOD_FRAME, METHOD_START, METHOD_FINISH, METHOD_CANCEL];

#[derive(Debug, Clone)]
pub struct MoonrakerConfig {
    pub url: String,
    pub api_key: String,
    pub auto_timelapse: bool,
    pub layer_frames: bool,
    pub render_on_cancel: bool,
    pub version: String,
}

impl Default for MoonrakerConfig {
    fn default() -> Self {
        Self {
            url: "ws://127.0.0.1:7125/websocket".into(),
            api_key: String::new(),
            auto_timelapse: true,
            layer_frames: true,
            render_on_cancel: true,
            version: env!("CARGO_PKG_VERSION").into(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Default)]
pub struct MoonrakerStatus {
    pub connected: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub klippy: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub print_state: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub filename: String,
    #[serde(skip_serializing_if = "is_zero_i64")]
    pub layer: i64,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub last_error: String,
    pub remote_methods: bool,
}

fn is_zero_i64(v: &i64) -> bool {
    *v == 0
}

type PendingMap = HashMap<u64, oneshot::Sender<Result<Value, String>>>;

pub struct MoonrakerAgent {
    cfg: MoonrakerConfig,
    tl: Arc<TimelapseManager>,
    st: Mutex<MoonrakerStatus>,
    tx: Mutex<Option<mpsc::UnboundedSender<String>>>,
    pending: Mutex<PendingMap>,
    next_id: AtomicU64,
}

impl MoonrakerAgent {
    pub fn new(cfg: MoonrakerConfig, tl: Arc<TimelapseManager>) -> Arc<Self> {
        Arc::new(Self {
            cfg,
            tl,
            st: Mutex::new(MoonrakerStatus::default()),
            tx: Mutex::new(None),
            pending: Mutex::new(HashMap::new()),
            next_id: AtomicU64::new(1),
        })
    }

    pub fn status(&self) -> MoonrakerStatus {
        self.st.lock().unwrap().clone()
    }

    pub async fn run(self: Arc<Self>, mut shutdown: watch::Receiver<bool>) {
        let mut backoff = Duration::from_secs(2);
        while !*shutdown.borrow() {
            let started = std::time::Instant::now();
            match self.session(shutdown.clone()).await {
                Ok(()) => {
                    if *shutdown.borrow() {
                        break;
                    }
                }
                Err(e) => {
                    if !*shutdown.borrow() {
                        self.st.lock().unwrap().last_error = e.clone();
                        tracing::warn!("moonraker: {e}");
                    }
                }
            }
            {
                let mut st = self.st.lock().unwrap();
                st.connected = false;
            }
            *self.tx.lock().unwrap() = None;
            self.fail_pending();

            if started.elapsed() > Duration::from_secs(30) {
                backoff = Duration::from_secs(2);
            }
            tokio::select! {
                _ = tokio::time::sleep(backoff) => {}
                _ = shutdown.changed() => {
                    if *shutdown.borrow() {
                        break;
                    }
                }
            }
            if backoff < Duration::from_secs(10) {
                backoff = (backoff + Duration::from_secs(2)).min(Duration::from_secs(10));
            }
        }
    }

    async fn session(self: &Arc<Self>, mut shutdown: watch::Receiver<bool>) -> Result<(), String> {
        let mut req = self
            .cfg
            .url
            .as_str()
            .into_client_request()
            .map_err(|e| format!("bad url: {e}"))?;
        if !self.cfg.api_key.is_empty() {
            let val = self
                .cfg
                .api_key
                .parse()
                .map_err(|e| format!("bad api key header: {e}"))?;
            req.headers_mut().insert("X-Api-Key", val);
        }

        let connect_res = tokio::time::timeout(
            Duration::from_secs(5),
            tokio_tungstenite::connect_async(req),
        )
        .await
        .map_err(|_| "connect timeout".to_string())?
        .map_err(|e| format!("connect failed: {e}"))?;
        let (ws, _resp) = connect_res;
        let (mut sink, mut stream) = ws.split();

        let (out_tx, mut out_rx) = mpsc::unbounded_channel::<String>();
        *self.tx.lock().unwrap() = Some(out_tx);

        let writer = tokio::spawn(async move {
            while let Some(msg) = out_rx.recv().await {
                let send = tokio::time::timeout(
                    Duration::from_secs(5),
                    sink.send(Message::Text(msg)),
                )
                .await;
                if !matches!(send, Ok(Ok(()))) {
                    break;
                }
            }
            let _ = sink.close().await;
        });

        let agent_rd = Arc::clone(self);
        let sd_rd = shutdown.clone();
        let reader = tokio::spawn(async move {
            while let Some(item) = stream.next().await {
                match item {
                    Ok(Message::Text(txt)) => {
                        agent_rd.handle_raw_message(&txt, &sd_rd);
                    }
                    Ok(Message::Close(_)) => break,
                    Err(e) => {
                        agent_rd.fail_pending();
                        return Err(format!("read error: {e}"));
                    }
                    _ => {}
                }
            }
            agent_rd.fail_pending();
            Ok(())
        });

        // Startup handshake
        self.call(
            "server.connection.identify",
            Some(json!({
                "client_name": "k2cam",
                "version": self.cfg.version,
                "type": "agent",
                "url": "https://github.com/sworrl/k2ctl",
            })),
        )
        .await
        .map_err(|e| format!("identify: {e}"))?;

        let mut remote = true;
        for m in REMOTE_METHODS {
            if let Err(e) = self
                .call(
                    "connection.register_remote_method",
                    Some(json!({ "method_name": m })),
                )
                .await
            {
                tracing::info!(
                    "moonraker: remote methods unavailable ({e}); serving server.extensions.request only"
                );
                remote = false;
                break;
            }
        }
        {
            let mut st = self.st.lock().unwrap();
            st.connected = true;
            st.remote_methods = remote;
            st.last_error.clear();
        }
        tracing::info!("moonraker: connected as agent (remote_methods={remote})");

        let sub_agent = Arc::clone(self);
        let sub_sd = shutdown.clone();
        let sub_task = tokio::spawn(async move {
            sub_agent.subscribe_loop(sub_sd).await;
        });

        let mut reader = reader;
        let res = tokio::select! {
            r = &mut reader => {
                match r {
                    Ok(inner) => inner,
                    Err(e) => Err(format!("reader panicked: {e}")),
                }
            }
            _ = shutdown.changed() => {
                Ok(())
            }
        };

        sub_task.abort();
        reader.abort();
        *self.tx.lock().unwrap() = None;
        writer.abort();
        self.fail_pending();
        res
    }

    async fn subscribe_loop(self: Arc<Self>, mut shutdown: watch::Receiver<bool>) {
        while !*shutdown.borrow() {
            let params = json!({
                "objects": {
                    "print_stats": ["state", "filename", "info"],
                    "webhooks": ["state"],
                    "virtual_sdcard": ["layer"],
                }
            });
            match self.call("printer.objects.subscribe", Some(params)).await {
                Ok(res) => {
                    if let Some(status_obj) = res.get("status").and_then(Value::as_object) {
                        self.apply_status(status_obj, true);
                    }
                    return;
                }
                Err(_) => {
                    tokio::select! {
                        _ = tokio::time::sleep(Duration::from_secs(5)) => {}
                        _ = shutdown.changed() => {
                            if *shutdown.borrow() {
                                return;
                            }
                        }
                    }
                }
            }
        }
    }

    fn send_json(&self, val: &Value) -> Result<(), String> {
        let txt = serde_json::to_string(val).map_err(|e| e.to_string())?;
        let tx = self.tx.lock().unwrap().clone();
        let Some(tx) = tx else {
            return Err("not connected".into());
        };
        tx.send(txt).map_err(|_| "writer closed".to_string())
    }

    async fn call(&self, method: &str, params: Option<Value>) -> Result<Value, String> {
        let id = self.next_id.fetch_add(1, Ordering::Relaxed);
        let (tx, rx) = oneshot::channel();
        self.pending.lock().unwrap().insert(id, tx);

        let mut msg = json!({
            "jsonrpc": "2.0",
            "method": method,
            "id": id,
        });
        if let Some(p) = params {
            msg["params"] = p;
        }
        if let Err(e) = self.send_json(&msg) {
            self.pending.lock().unwrap().remove(&id);
            return Err(e);
        }

        match tokio::time::timeout(Duration::from_secs(10), rx).await {
            Ok(Ok(r)) => r,
            Ok(Err(_)) => Err("connection lost".into()),
            Err(_) => {
                self.pending.lock().unwrap().remove(&id);
                Err(format!("{method}: no reply"))
            }
        }
    }

    pub fn send_event(&self, event: &str, data: Value) {
        if !self.st.lock().unwrap().connected {
            return;
        }
        let msg = json!({
            "jsonrpc": "2.0",
            "method": "connection.send_event",
            "params": {
                "event": event,
                "data": data,
            }
        });
        let _ = self.send_json(&msg);
    }

    fn reply(&self, id: Value, result: Option<Value>, err: Option<(i64, String)>) {
        let out = match err {
            Some((code, msg)) => json!({
                "jsonrpc": "2.0",
                "id": id,
                "error": { "code": code, "message": msg },
            }),
            None => json!({
                "jsonrpc": "2.0",
                "id": id,
                "result": result.unwrap_or_else(|| Value::String("ok".into())),
            }),
        };
        let _ = self.send_json(&out);
    }

    fn fail_pending(&self) {
        let mut p = self.pending.lock().unwrap();
        for (_, tx) in p.drain() {
            let _ = tx.send(Err("connection lost".into()));
        }
    }

    fn handle_raw_message(self: &Arc<Self>, raw: &str, shutdown: &watch::Receiver<bool>) {
        let Ok(v) = serde_json::from_str::<Value>(raw) else {
            return;
        };
        let Some(obj) = v.as_object() else {
            return;
        };
        let id_val = obj.get("id").filter(|x| !x.is_null()).cloned();
        let method = obj.get("method").and_then(Value::as_str).unwrap_or("");
        let params = obj.get("params").cloned().unwrap_or(Value::Null);

        match (id_val, method.is_empty()) {
            (Some(id), true) => {
                if let Some(id_num) = id.as_u64() {
                    if let Some(tx) = self.pending.lock().unwrap().remove(&id_num) {
                        if let Some(err) = obj.get("error").and_then(Value::as_object) {
                            let msg = err
                                .get("message")
                                .and_then(Value::as_str)
                                .unwrap_or("rpc error");
                            let _ = tx.send(Err(msg.to_string()));
                        } else {
                            let res = obj.get("result").cloned().unwrap_or(Value::Null);
                            let _ = tx.send(Ok(res));
                        }
                    }
                }
            }
            (Some(id), false) => {
                let agent = Arc::clone(self);
                let method = method.to_string();
                tokio::spawn(async move {
                    agent.handle_request(id, &method, params).await;
                });
            }
            (None, false) => {
                self.handle_notify(method, params, shutdown);
            }
            (None, true) => {}
        }
    }

    async fn handle_request(self: &Arc<Self>, id: Value, method: &str, params: Value) {
        let outcome: Result<Value, (i64, String)> = match method {
            METHOD_FRAME => match self.tl.frame("macro").await {
                Ok(()) => Ok(serde_json::to_value(self.tl.status()).unwrap_or(Value::Null)),
                Err(e) => Err((-32000, e.to_string())),
            },
            METHOD_START => {
                let mut name = remote_name(&params);
                if name.is_empty() {
                    name = job_name(&self.status().filename, Utc::now());
                }
                match self.tl.start(&name).await {
                    Ok(()) => {
                        let st = serde_json::to_value(self.tl.status()).unwrap_or(Value::Null);
                        self.send_event("timelapse", st.clone());
                        Ok(st)
                    }
                    Err(e) => Err((-32000, e.to_string())),
                }
            }
            METHOD_FINISH => match self.tl.finish().await {
                Ok(res) => {
                    let rv = serde_json::to_value(&res).unwrap_or(Value::Null);
                    self.send_event("timelapse", json!({ "rendered": rv }));
                    Ok(rv)
                }
                Err(e) => Err((-32000, e.to_string())),
            },
            METHOD_CANCEL => match self.tl.cancel() {
                Ok(()) => {
                    let st = serde_json::to_value(self.tl.status()).unwrap_or(Value::Null);
                    self.send_event("timelapse", st.clone());
                    Ok(st)
                }
                Err(e) => Err((-32000, e.to_string())),
            },
            METHOD_STATUS => Ok(json!({
                "timelapse": self.tl.status(),
                "moonraker": self.status(),
            })),
            _ => Err((-32601, format!("Method not found: {method}"))),
        };
        match outcome {
            Ok(res) => self.reply(id, Some(res), None),
            Err(e) => self.reply(id, None, Some(e)),
        }
    }

    fn handle_notify(self: &Arc<Self>, method: &str, params: Value, shutdown: &watch::Receiver<bool>) {
        match method {
            METHOD_FRAME => {
                let agent = Arc::clone(self);
                tokio::spawn(async move {
                    if let Err(e) = agent.tl.frame("macro").await {
                        tracing::warn!("timelapse: frame (macro): {e}");
                    }
                });
            }
            METHOD_START => {
                let mut name = remote_name(&params);
                let agent = Arc::clone(self);
                tokio::spawn(async move {
                    if name.is_empty() {
                        name = job_name(&agent.status().filename, Utc::now());
                    }
                    if let Err(e) = agent.tl.start(&name).await {
                        tracing::warn!("moonraker: timelapse start: {e}");
                    }
                    agent.send_event(
                        "timelapse",
                        serde_json::to_value(agent.tl.status()).unwrap_or(Value::Null),
                    );
                });
            }
            METHOD_FINISH => {
                let agent = Arc::clone(self);
                tokio::spawn(async move {
                    agent.finish_job().await;
                });
            }
            METHOD_CANCEL => {
                let agent = Arc::clone(self);
                tokio::spawn(async move {
                    let _ = agent.tl.cancel();
                    agent.send_event(
                        "timelapse",
                        serde_json::to_value(agent.tl.status()).unwrap_or(Value::Null),
                    );
                });
            }
            "notify_status_update" => {
                if let Some(obj) = params
                    .as_array()
                    .and_then(|a| a.first())
                    .and_then(Value::as_object)
                {
                    self.apply_status(obj, false);
                }
            }
            "notify_klippy_ready" => {
                self.st.lock().unwrap().klippy = "ready".into();
                let agent = Arc::clone(self);
                let rx = shutdown.clone();
                tokio::spawn(async move {
                    agent.subscribe_loop(rx).await;
                });
            }
            "notify_klippy_shutdown" => {
                self.st.lock().unwrap().klippy = "shutdown".into();
            }
            "notify_klippy_disconnected" => {
                self.st.lock().unwrap().klippy = "disconnected".into();
            }
            _ => {}
        }
    }

    async fn finish_job(&self) {
        match self.tl.finish().await {
            Ok(res) => {
                let rv = serde_json::to_value(&res).unwrap_or(Value::Null);
                self.send_event("timelapse", json!({ "rendered": rv }));
            }
            Err(e) => {
                tracing::warn!("timelapse: finish: {e}");
            }
        }
    }

    pub fn apply_status(self: &Arc<Self>, st_obj: &serde_json::Map<String, Value>, initial: bool) {
        if let Some(wh) = st_obj.get("webhooks").and_then(Value::as_object) {
            if let Some(s) = wh.get("state").and_then(Value::as_str) {
                if !s.is_empty() {
                    self.st.lock().unwrap().klippy = s.to_string();
                }
            }
        }

        let sd_layer = st_obj
            .get("virtual_sdcard")
            .and_then(Value::as_object)
            .and_then(|v| v.get("layer"))
            .and_then(Value::as_i64);

        let ps = st_obj.get("print_stats").and_then(Value::as_object);
        if ps.is_none() && sd_layer.is_none() {
            return;
        }

        let (prev, cur, file, layer, layer_changed) = {
            let mut st = self.st.lock().unwrap();
            let prev = st.print_state.clone();
            let prev_layer = st.layer;
            let mut ps_layer: Option<i64> = None;

            if let Some(ps_obj) = ps {
                if let Some(s) = ps_obj.get("state").and_then(Value::as_str) {
                    st.print_state = s.to_string();
                }
                if let Some(f) = ps_obj.get("filename").and_then(Value::as_str) {
                    st.filename = f.to_string();
                }
                ps_layer = ps_obj
                    .get("info")
                    .and_then(Value::as_object)
                    .and_then(|i| i.get("current_layer"))
                    .and_then(Value::as_i64);
            }

            let mut layer_changed = false;
            if let Some(l) = ps_layer.filter(|&l| l > 0) {
                layer_changed = l != prev_layer;
                st.layer = l;
            } else if let Some(l) = sd_layer.filter(|&l| l > 0) {
                layer_changed = l != prev_layer;
                st.layer = l;
            }

            (prev, st.print_state.clone(), st.filename.clone(), st.layer, layer_changed)
        };

        let changed = initial || cur != prev;
        let (active, macro_seen) = self.tl.active();

        if self.cfg.auto_timelapse {
            if cur == "printing" && !active && changed && prev != "paused" {
                let agent = Arc::clone(self);
                tokio::spawn(async move {
                    let name = job_name(&file, Utc::now());
                    if let Err(e) = agent.tl.start(&name).await {
                        tracing::warn!("timelapse: auto start: {e}");
                    }
                    agent.send_event(
                        "timelapse",
                        serde_json::to_value(agent.tl.status()).unwrap_or(Value::Null),
                    );
                });
            } else if active && cur == "complete" && changed {
                let agent = Arc::clone(self);
                tokio::spawn(async move {
                    agent.finish_job().await;
                });
            } else if active
                && matches!(cur.as_str(), "cancelled" | "error" | "standby")
                && changed
            {
                let agent = Arc::clone(self);
                if self.cfg.render_on_cancel {
                    tokio::spawn(async move {
                        agent.finish_job().await;
                    });
                } else {
                    tokio::spawn(async move {
                        let _ = agent.tl.cancel();
                    });
                }
            }
        }

        if self.cfg.layer_frames && !initial && layer_changed && cur == "printing" && !macro_seen && layer > 0 {
            let agent = Arc::clone(self);
            tokio::spawn(async move {
                if let Err(e) = agent.tl.frame("layer").await {
                    tracing::warn!("timelapse: frame (layer): {e}");
                }
            });
        }
    }
}

pub fn remote_name(params: &Value) -> String {
    if let Some(obj) = params.as_object() {
        return obj
            .get("name")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string();
    }
    if let Some(arr) = params.as_array() {
        if let Some(obj) = arr.first().and_then(Value::as_object) {
            return obj
                .get("name")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
        }
    }
    String::new()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::hub::Hub;
    use crate::timelapse::TimelapseConfig;

    #[test]
    fn remote_name_handles_object_and_array() {
        assert_eq!(remote_name(&json!({"name": "benchy"})), "benchy");
        assert_eq!(remote_name(&json!([{"name": "frame"}])), "frame");
        assert_eq!(remote_name(&json!({})), "");
        assert_eq!(remote_name(&Value::Null), "");
    }

    #[tokio::test]
    async fn apply_status_tracks_print_and_virtual_sdcard_layer() {
        let hub = Hub::new();
        hub.publish(
            vec![vec![0x67, 0x42, 0x00, 0x1e], vec![0x68, 0xce, 0x38, 0x80], vec![0x65, 0x01]],
            std::time::Instant::now(),
        );
        let dir = std::env::temp_dir().join(format!(
            "k2cam_mr_test_{}_{}",
            std::process::id(),
            Utc::now().timestamp_nanos_opt().unwrap_or(0)
        ));
        let tl = TimelapseManager::new(
            TimelapseConfig {
                dir: dir.clone(),
                work_dir: dir.join(".k2cam"),
                min_free_mb: 0,
                frame_timeout: Duration::from_millis(50),
                ..Default::default()
            },
            Arc::clone(&hub),
        );
        let agent = MoonrakerAgent::new(
            MoonrakerConfig {
                auto_timelapse: true,
                layer_frames: true,
                render_on_cancel: false,
                ..Default::default()
            },
            Arc::clone(&tl),
        );

        let s1 = json!({
            "webhooks": { "state": "ready" },
            "print_stats": { "state": "printing", "filename": "xmas_frame.gcode", "info": {} },
            "virtual_sdcard": { "layer": 0 }
        });
        agent.apply_status(s1.as_object().unwrap(), true);
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert_eq!(agent.status().klippy, "ready");
        assert!(tl.status().active);
        assert!(tl.status().name.starts_with("xmas_frame_"));

        let s2 = json!({
            "virtual_sdcard": { "layer": 1 }
        });
        agent.apply_status(s2.as_object().unwrap(), false);
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert_eq!(agent.status().layer, 1);
        assert_eq!(tl.status().frames, 1);

        let s3 = json!({
            "print_stats": { "state": "cancelled" }
        });
        agent.apply_status(s3.as_object().unwrap(), false);
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert!(!tl.status().active);

        let _ = std::fs::remove_dir_all(&dir);
    }
}
