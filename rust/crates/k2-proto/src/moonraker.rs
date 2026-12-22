use anyhow::{anyhow, Result};
use futures_util::{SinkExt, StreamExt};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::HashMap;
use std::future::Future;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::sync::Arc;
use std::time::Duration;
use tokio::sync::{mpsc, oneshot, Mutex};
use tokio_tungstenite::{connect_async, tungstenite::Message};
use tracing::{info, warn};

#[derive(Debug, Clone, Serialize, Deserialize, thiserror::Error)]
#[error("{code}: {message}")]
pub struct RpcError {
    pub code: i32,
    pub message: String,
}

impl RpcError {
    pub fn new(code: i32, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
        }
    }
}

pub type HandlerFuture = Pin<Box<dyn Future<Output = std::result::Result<Value, RpcError>> + Send>>;
pub type AgentHandler = Arc<dyn Fn(Value) -> HandlerFuture + Send + Sync>;
pub type NotifyCallback = Arc<dyn Fn(String, Value) + Send + Sync>;
pub type ConnectCallback = Arc<dyn Fn() + Send + Sync>;
pub type DisconnectCallback = Arc<dyn Fn() + Send + Sync>;

#[derive(Debug, Clone)]
pub struct MoonrakerOptions {
    pub ws_url: String,
    pub http_url: String,
    pub api_key: String,
    pub agent_name: String,
    pub version: String,
    pub project_url: String,
    pub reconnect_max: Duration,
}

impl Default for MoonrakerOptions {
    fn default() -> Self {
        Self {
            ws_url: "ws://127.0.0.1:7125/websocket".to_string(),
            http_url: "http://127.0.0.1:7125".to_string(),
            api_key: String::new(),
            agent_name: "k2core".to_string(),
            version: env!("CARGO_PKG_VERSION").to_string(),
            project_url: "https://github.com/sworrl/k2ctl".to_string(),
            reconnect_max: Duration::from_secs(30),
        }
    }
}

pub struct MoonrakerClient {
    opts: MoonrakerOptions,
    http: reqwest::Client,
    handlers: Mutex<HashMap<String, AgentHandler>>,
    pending: Mutex<HashMap<i64, oneshot::Sender<std::result::Result<Value, RpcError>>>>,
    write_tx: Mutex<Option<mpsc::UnboundedSender<String>>>,
    next_id: AtomicI64,
    connected: AtomicBool,
    remote_methods: AtomicBool,
    on_notify: Mutex<Option<NotifyCallback>>,
    on_connect: Mutex<Option<ConnectCallback>>,
    on_disconnect: Mutex<Option<DisconnectCallback>>,
}

impl MoonrakerClient {
    pub fn new(opts: MoonrakerOptions) -> Arc<Self> {
        let http = reqwest::Client::builder()
            .timeout(Duration::from_secs(10))
            .build()
            .expect("reqwest client");
        Arc::new(Self {
            opts,
            http,
            handlers: Mutex::new(HashMap::new()),
            pending: Mutex::new(HashMap::new()),
            write_tx: Mutex::new(None),
            next_id: AtomicI64::new(1),
            connected: AtomicBool::new(false),
            remote_methods: AtomicBool::new(false),
            on_notify: Mutex::new(None),
            on_connect: Mutex::new(None),
            on_disconnect: Mutex::new(None),
        })
    }

    pub async fn handle<F, Fut>(&self, method: &str, f: F)
    where
        F: Fn(Value) -> Fut + Send + Sync + 'static,
        Fut: Future<Output = std::result::Result<Value, RpcError>> + Send + 'static,
    {
        self.handlers
            .lock()
            .await
            .insert(method.to_string(), Arc::new(move |v| Box::pin(f(v))));
    }

    pub async fn set_on_notify<F>(&self, f: F)
    where
        F: Fn(String, Value) + Send + Sync + 'static,
    {
        *self.on_notify.lock().await = Some(Arc::new(f));
    }

    pub async fn set_on_connect<F>(&self, f: F)
    where
        F: Fn() + Send + Sync + 'static,
    {
        *self.on_connect.lock().await = Some(Arc::new(f));
    }

    pub async fn set_on_disconnect<F>(&self, f: F)
    where
        F: Fn() + Send + Sync + 'static,
    {
        *self.on_disconnect.lock().await = Some(Arc::new(f));
    }

    pub fn is_connected(&self) -> bool {
        self.connected.load(Ordering::Relaxed)
    }

    pub fn has_remote_methods(&self) -> bool {
        self.remote_methods.load(Ordering::Relaxed)
    }

    pub fn http(&self) -> &reqwest::Client {
        &self.http
    }

    pub fn http_base(&self) -> &str {
        self.opts.http_url.trim_end_matches('/')
    }

    pub async fn http_get_json(&self, path: &str) -> Result<Value> {
        let url = format!("{}{}", self.http_base(), path);
        let mut req = self.http.get(&url);
        if !self.opts.api_key.is_empty() {
            req = req.header("X-Api-Key", &self.opts.api_key);
        }
        let resp = req.send().await?.error_for_status()?;
        Ok(resp.json::<Value>().await?)
    }

    pub async fn http_post_json(&self, path: &str, body: Value) -> Result<Value> {
        let url = format!("{}{}", self.http_base(), path);
        let mut req = self.http.post(&url).json(&body);
        if !self.opts.api_key.is_empty() {
            req = req.header("X-Api-Key", &self.opts.api_key);
        }
        let resp = req.send().await?.error_for_status()?;
        Ok(resp.json::<Value>().await?)
    }

    pub async fn http_gcode(&self, script: &str) -> Result<()> {
        let url = format!("{}/printer/gcode/script", self.http_base());
        let mut req = self.http.post(&url).json(&json!({ "script": script }));
        if !self.opts.api_key.is_empty() {
            req = req.header("X-Api-Key", &self.opts.api_key);
        }
        req.send().await?.error_for_status()?;
        Ok(())
    }

    pub async fn run(self: Arc<Self>, mut shutdown: tokio::sync::watch::Receiver<bool>) {
        let mut backoff = Duration::from_secs(1);
        loop {
            if *shutdown.borrow() {
                return;
            }
            let started = std::time::Instant::now();
            let res = self.clone().session(&mut shutdown).await;
            if *shutdown.borrow() {
                return;
            }
            if started.elapsed() > Duration::from_secs(60) {
                backoff = Duration::from_secs(1);
            }
            if let Err(e) = res {
                warn!("moonraker: {e}, reconnect in {backoff:?}");
            }
            tokio::select! {
                _ = tokio::time::sleep(backoff) => {}
                _ = shutdown.changed() => return,
            }
            backoff = (backoff * 2).min(self.opts.reconnect_max);
        }
    }

    async fn session(
        self: Arc<Self>,
        shutdown: &mut tokio::sync::watch::Receiver<bool>,
    ) -> Result<()> {
        let (ws, _) = connect_async(&self.opts.ws_url).await?;
        let (mut sink, mut stream) = ws.split();
        let (tx, mut rx) = mpsc::unbounded_channel::<String>();
        *self.write_tx.lock().await = Some(tx);

        let writer = tokio::spawn(async move {
            while let Some(msg) = rx.recv().await {
                if sink.send(Message::Text(msg)).await.is_err() {
                    break;
                }
            }
        });

        let this = self.clone();
        let reader = tokio::spawn(async move {
            while let Some(item) = stream.next().await {
                let msg = match item {
                    Ok(Message::Text(t)) => t,
                    Ok(Message::Close(_)) => break,
                    Ok(_) => continue,
                    Err(_) => break,
                };
                this.handle_ws_message(&msg).await;
            }
        });

        if let Err(e) = self.handshake().await {
            self.drop_session().await;
            writer.abort();
            reader.abort();
            return Err(anyhow!("identify: {e}"));
        }

        self.connected.store(true, Ordering::Relaxed);
        info!("moonraker: connected as agent {}", self.opts.agent_name);
        if let Some(cb) = self.on_connect.lock().await.clone() {
            tokio::spawn(async move { cb() });
        }

        tokio::select! {
            _ = reader => {}
            _ = shutdown.changed() => {}
        }
        writer.abort();
        self.drop_session().await;
        Ok(())
    }

    async fn drop_session(&self) {
        self.connected.store(false, Ordering::Relaxed);
        self.remote_methods.store(false, Ordering::Relaxed);
        *self.write_tx.lock().await = None;
        self.pending.lock().await.clear();
        if let Some(cb) = self.on_disconnect.lock().await.clone() {
            cb();
        }
    }

    async fn handshake(&self) -> Result<()> {
        let mut params = serde_json::Map::new();
        params.insert("client_name".into(), json!(self.opts.agent_name));
        params.insert("version".into(), json!(self.opts.version));
        params.insert("type".into(), json!("agent"));
        params.insert("url".into(), json!(self.opts.project_url));
        if !self.opts.api_key.is_empty() {
            params.insert("api_key".into(), json!(self.opts.api_key));
        }
        self.call_inner("server.connection.identify", Some(Value::Object(params)), true, Duration::from_secs(15)).await?;

        self.remote_methods.store(false, Ordering::Relaxed);
        let names: Vec<String> = self.handlers.lock().await.keys().cloned().collect();
        for name in &names {
            if let Err(e) = self
                .call_inner(
                    "connection.register_remote_method",
                    Some(json!({"method_name": name})),
                    true,
                    Duration::from_secs(10),
                )
                .await
            {
                info!("moonraker: register_remote_method unavailable ({name}: {e}); server.extensions.request still works");
                return Ok(());
            }
        }
        self.remote_methods.store(!names.is_empty(), Ordering::Relaxed);
        Ok(())
    }

    async fn handle_ws_message(self: &Arc<Self>, raw: &str) {
        let Ok(v) = serde_json::from_str::<Value>(raw) else {
            return;
        };
        let method = v.get("method").and_then(|m| m.as_str()).unwrap_or("");
        let id = v.get("id").cloned();

        if method.is_empty() {
            if let Some(req_id) = id.as_ref().and_then(|x| x.as_i64()) {
                if let Some(tx) = self.pending.lock().await.remove(&req_id) {
                    if let Some(err) = v.get("error").filter(|e| !e.is_null()) {
                        let code = err.get("code").and_then(|c| c.as_i64()).unwrap_or(500) as i32;
                        let msg = err.get("message").and_then(|m| m.as_str()).unwrap_or("rpc error").to_string();
                        let _ = tx.send(Err(RpcError::new(code, msg)));
                    } else {
                        let _ = tx.send(Ok(v.get("result").cloned().unwrap_or(Value::Null)));
                    }
                }
            }
            return;
        }

        let handler = self.handlers.lock().await.get(method).cloned();
        if let Some(h) = handler {
            let params = unwrap_params(v.get("params").cloned().unwrap_or(Value::Null));
            let this = self.clone();
            let mname = method.to_string();
            tokio::spawn(async move {
                let res = h(params).await;
                if let Some(req_id) = id.filter(|x| !x.is_null()) {
                    let reply = match res {
                        Ok(val) => json!({"jsonrpc": "2.0", "id": req_id, "result": val}),
                        Err(e) => json!({"jsonrpc": "2.0", "id": req_id, "error": e}),
                    };
                    let _ = this.send_json(reply).await;
                } else if let Err(e) = res {
                    warn!("moonraker: {mname}: {e}");
                }
            });
        } else if let Some(req_id) = id.filter(|x| !x.is_null()) {
            let _ = self
                .send_json(json!({
                    "jsonrpc": "2.0",
                    "id": req_id,
                    "error": RpcError::new(-32601, format!("Method not found: {method}"))
                }))
                .await;
        } else if let Some(cb) = self.on_notify.lock().await.clone() {
            let params = v.get("params").cloned().unwrap_or(Value::Null);
            cb(method.to_string(), params);
        }
    }

    async fn send_json(&self, val: Value) -> Result<()> {
        let s = serde_json::to_string(&val)?;
        let tx = self.write_tx.lock().await.clone().ok_or_else(|| anyhow!("moonraker not connected"))?;
        tx.send(s).map_err(|_| anyhow!("moonraker write channel closed"))
    }

    pub async fn call(&self, method: &str, params: Option<Value>, timeout: Duration) -> Result<Value> {
        self.call_inner(method, params, false, timeout).await
    }

    pub async fn call_extension(
        &self,
        agent: &str,
        method: &str,
        arguments: Value,
        timeout: Duration,
    ) -> Result<Value> {
        self.call(
            "server.extensions.request",
            Some(json!({
                "agent": agent,
                "method": method,
                "arguments": arguments,
            })),
            timeout,
        )
        .await
    }

    async fn call_inner(&self, method: &str, params: Option<Value>, during_handshake: bool, timeout: Duration) -> Result<Value> {
        if !during_handshake && !self.is_connected() {
            return Err(anyhow!("moonraker not connected"));
        }
        let id = self.next_id.fetch_add(1, Ordering::Relaxed);
        let (tx, rx) = oneshot::channel();
        self.pending.lock().await.insert(id, tx);
        let mut req = json!({"jsonrpc": "2.0", "method": method, "id": id});
        if let Some(p) = params {
            req.as_object_mut().unwrap().insert("params".into(), p);
        }
        if let Err(e) = self.send_json(req).await {
            self.pending.lock().await.remove(&id);
            return Err(e);
        }
        match tokio::time::timeout(timeout, rx).await {
            Ok(Ok(Ok(res))) => Ok(res),
            Ok(Ok(Err(e))) => Err(anyhow!("{e}")),
            Ok(Err(_)) => Err(anyhow!("moonraker disconnected")),
            Err(_) => {
                self.pending.lock().await.remove(&id);
                Err(anyhow!("moonraker {method} timed out"))
            }
        }
    }

    pub async fn script(&self, gcode: &str, timeout: Duration) -> Result<()> {
        self.call("printer.gcode.script", Some(json!({"script": gcode})), timeout)
            .await
            .map(|_| ())
    }

    pub async fn send_event(&self, event: &str, data: Value) -> Result<()> {
        if !self.is_connected() {
            return Err(anyhow!("moonraker not connected"));
        }
        self.send_json(json!({
            "jsonrpc": "2.0",
            "method": "connection.send_event",
            "params": {"event": event, "data": data}
        }))
        .await
    }
}

pub fn ws_to_http(ws_url: &str) -> String {
    let base = ws_url
        .trim_end_matches('/')
        .trim_end_matches("/websocket")
        .trim_end_matches('/');
    if let Some(rest) = base.strip_prefix("wss://") {
        format!("https://{rest}")
    } else if let Some(rest) = base.strip_prefix("ws://") {
        format!("http://{rest}")
    } else {
        base.to_string()
    }
}

fn unwrap_params(p: Value) -> Value {
    if let Some(arr) = p.as_array() {
        if arr.len() == 1 {
            return arr[0].clone();
        }
    }
    p
}
