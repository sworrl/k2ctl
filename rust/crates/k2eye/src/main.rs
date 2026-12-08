use std::fs;
use std::io::{BufRead, Write};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use anyhow::{bail, Context, Result};
use axum::body::Body;
use axum::extract::State;
use axum::http::{header, HeaderMap, StatusCode};
use axum::response::Response;
use axum::routing::{get, post};
use axum::{Json, Router};
use base64::engine::general_purpose::STANDARD;
use base64::Engine;
use chrono::Utc;
use clap::{Parser, Subcommand};
use rand::RngCore;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};

#[derive(Debug, Parser)]
#[command(name = "k2eye", version, about = "Camera + vision inspection daemon and MCP server for OpenK2")]
struct Cli {
    #[arg(long)]
    dir: Option<PathBuf>,
    #[command(subcommand)]
    cmd: Cmd,
}

#[derive(Debug, Subcommand)]
enum Cmd {
    Init {
        #[arg(long)]
        printer: String,
        #[arg(long)]
        force: bool,
    },
    Token {
        #[command(subcommand)]
        sub: TokenCmd,
    },
    Serve,
    Mcp {
        #[arg(long, default_value = "http://127.0.0.1:8087")]
        url: String,
        #[arg(long)]
        token_file: Option<PathBuf>,
    },
    Snap {
        out: PathBuf,
    },
    Analyze {
        #[arg(long, default_value = "print")]
        check: String,
    },
}

#[derive(Debug, Subcommand)]
enum TokenCmd {
    Add { name: String, scopes: String },
    List,
    Revoke { name: String },
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EyeConfig {
    pub printer: String,
    pub listen: String,
    pub k2ctl_url: String,
    pub snapshot_url: String,
}

impl EyeConfig {
    pub fn for_printer(printer: &str) -> Self {
        let host = printer.trim();
        Self {
            printer: host.into(),
            listen: "127.0.0.1:8087".into(),
            k2ctl_url: format!("http://{host}:8085"),
            snapshot_url: format!("http://{host}:8085/api/camera/snapshot.jpg"),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TokenRecord {
    pub name: String,
    pub hash: String,
    pub scopes: Vec<String>,
    pub created: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct TokenStore {
    pub tokens: Vec<TokenRecord>,
}

impl TokenStore {
    pub fn load(path: &Path) -> Result<Self> {
        if !path.exists() {
            return Ok(Self::default());
        }
        let data = fs::read(path)?;
        Ok(serde_json::from_slice(&data)?)
    }

    pub fn save(&self, path: &Path) -> Result<()> {
        if let Some(p) = path.parent() {
            fs::create_dir_all(p)?;
        }
        let tmp = path.with_extension("tmp");
        fs::write(&tmp, serde_json::to_vec_pretty(self)?)?;
        fs::rename(&tmp, path)?;
        Ok(())
    }

    pub fn add(&mut self, name: &str, scopes: Vec<String>) -> String {
        let mut raw = [0u8; 24];
        rand::thread_rng().fill_bytes(&mut raw);
        let secret = format!("k2e_{}", hex::encode(raw));
        let hash = hash_token(&secret);
        self.tokens.retain(|t| t.name != name);
        self.tokens.push(TokenRecord {
            name: name.into(),
            hash,
            scopes,
            created: Utc::now().to_rfc3339(),
        });
        secret
    }

    pub fn revoke(&mut self, name: &str) -> bool {
        let before = self.tokens.len();
        self.tokens.retain(|t| t.name != name);
        self.tokens.len() != before
    }

    pub fn authorize(&self, secret: &str, scope: &str) -> bool {
        let h = hash_token(secret);
        self.tokens
            .iter()
            .any(|t| t.hash == h && t.scopes.iter().any(|s| s == scope))
    }
}

fn hash_token(secret: &str) -> String {
    let mut hasher = Sha256::new();
    hasher.update(secret.as_bytes());
    hex::encode(hasher.finalize())
}

fn default_dir() -> PathBuf {
    if let Some(home) = std::env::var_os("HOME").or_else(|| std::env::var_os("USERPROFILE")) {
        PathBuf::from(home).join(".config/k2eye")
    } else {
        PathBuf::from(".k2eye")
    }
}

#[derive(Clone)]
struct EyeState {
    cfg: EyeConfig,
    tokens: Arc<TokenStore>,
    http: reqwest::Client,
}

fn bearer_from_headers(headers: &HeaderMap) -> Option<String> {
    let v = headers.get(header::AUTHORIZATION)?.to_str().ok()?;
    v.strip_prefix("Bearer ").map(|s| s.trim().to_string())
}

fn router(st: EyeState) -> Router {
    Router::new()
        .route("/status", get(h_status))
        .route("/snapshot.jpg", get(h_snapshot))
        .route("/mcp", post(h_mcp))
        .with_state(st)
}

async fn h_status(
    State(st): State<EyeState>,
    headers: HeaderMap,
) -> Result<Json<Value>, StatusCode> {
    let tok = bearer_from_headers(&headers).ok_or(StatusCode::UNAUTHORIZED)?;
    if !st.tokens.authorize(&tok, "view") {
        return Err(StatusCode::FORBIDDEN);
    }
    let v: Value = st
        .http
        .get(format!("{}/api/status", st.cfg.k2ctl_url))
        .send()
        .await
        .map_err(|_| StatusCode::BAD_GATEWAY)?
        .json()
        .await
        .map_err(|_| StatusCode::BAD_GATEWAY)?;
    Ok(Json(v))
}

async fn h_snapshot(
    State(st): State<EyeState>,
    headers: HeaderMap,
) -> Result<Response<Body>, StatusCode> {
    let tok = bearer_from_headers(&headers).ok_or(StatusCode::UNAUTHORIZED)?;
    if !st.tokens.authorize(&tok, "view") {
        return Err(StatusCode::FORBIDDEN);
    }
    let bytes = st
        .http
        .get(&st.cfg.snapshot_url)
        .send()
        .await
        .map_err(|_| StatusCode::BAD_GATEWAY)?
        .bytes()
        .await
        .map_err(|_| StatusCode::BAD_GATEWAY)?;
    Ok(Response::builder()
        .status(StatusCode::OK)
        .header(header::CONTENT_TYPE, "image/jpeg")
        .body(Body::from(bytes))
        .unwrap())
}

async fn h_mcp(
    State(st): State<EyeState>,
    headers: HeaderMap,
    Json(req): Json<Value>,
) -> Result<Json<Value>, StatusCode> {
    let tok = bearer_from_headers(&headers).ok_or(StatusCode::UNAUTHORIZED)?;
    if !st.tokens.authorize(&tok, "view") {
        return Err(StatusCode::FORBIDDEN);
    }
    let reply = handle_mcp_rpc(&st, &tok, &req).await;
    Ok(Json(reply))
}

async fn handle_mcp_rpc(st: &EyeState, tok: &str, req: &Value) -> Value {
    let id = req.get("id").cloned().unwrap_or(Value::Null);
    let method = req.get("method").and_then(|m| m.as_str()).unwrap_or("");
    match method {
        "initialize" => json!({
            "jsonrpc": "2.0",
            "id": id,
            "result": {
                "protocolVersion": "2025-06-18",
                "serverInfo": { "name": "k2eye", "version": env!("CARGO_PKG_VERSION") },
                "capabilities": { "tools": {} }
            }
        }),
        "tools/list" => {
            let mut tools = vec![
                json!({
                    "name": "printer_status",
                    "description": "Current OpenK2 printer status from k2ctl",
                    "inputSchema": { "type": "object", "properties": {} }
                }),
                json!({
                    "name": "camera_snapshot",
                    "description": "Latest chamber camera JPEG snapshot",
                    "inputSchema": { "type": "object", "properties": {} }
                }),
            ];
            if st.tokens.authorize(tok, "control") {
                tools.push(json!({
                    "name": "pause_print",
                    "description": "Pause the running print (confirm: true required)",
                    "inputSchema": {
                        "type": "object",
                        "properties": { "confirm": { "type": "boolean" } },
                        "required": ["confirm"]
                    }
                }));
            }
            json!({ "jsonrpc": "2.0", "id": id, "result": { "tools": tools } })
        }
        "tools/call" => {
            let tool_name = req
                .pointer("/params/name")
                .and_then(|v| v.as_str())
                .unwrap_or("");
            match tool_name {
                "printer_status" => match st.http.get(format!("{}/api/status", st.cfg.k2ctl_url)).send().await {
                    Ok(r) => {
                        let txt = r.text().await.unwrap_or_default();
                        json!({
                            "jsonrpc": "2.0",
                            "id": id,
                            "result": { "content": [{ "type": "text", "text": txt }] }
                        })
                    }
                    Err(e) => rpc_err(id, -32000, &e.to_string()),
                },
                "camera_snapshot" => match st.http.get(&st.cfg.snapshot_url).send().await {
                    Ok(r) => {
                        let b = r.bytes().await.unwrap_or_default();
                        let b64 = STANDARD.encode(b);
                        json!({
                            "jsonrpc": "2.0",
                            "id": id,
                            "result": { "content": [{ "type": "image", "data": b64, "mimeType": "image/jpeg" }] }
                        })
                    }
                    Err(e) => rpc_err(id, -32000, &e.to_string()),
                },
                "pause_print" => {
                    if !st.tokens.authorize(tok, "control") {
                        return rpc_err(id, -32602, "missing control scope");
                    }
                    let confirm = req
                        .pointer("/params/arguments/confirm")
                        .and_then(|v| v.as_bool())
                        .unwrap_or(false);
                    if !confirm {
                        return rpc_err(id, -32602, "confirm: true required");
                    }
                    match st
                        .http
                        .post(format!("{}/api/print/pause", st.cfg.k2ctl_url))
                        .json(&json!({}))
                        .send()
                        .await
                    {
                        Ok(_) => json!({
                            "jsonrpc": "2.0",
                            "id": id,
                            "result": { "content": [{ "type": "text", "text": "paused" }] }
                        }),
                        Err(e) => rpc_err(id, -32000, &e.to_string()),
                    }
                }
                _ => rpc_err(id, -32601, "unknown tool"),
            }
        }
        _ => rpc_err(id, -32601, "method not found"),
    }
}

fn rpc_err(id: Value, code: i32, msg: &str) -> Value {
    json!({ "jsonrpc": "2.0", "id": id, "error": { "code": code, "message": msg } })
}

#[tokio::main]
async fn main() -> Result<()> {
    let cli = Cli::parse();
    let dir = cli
        .dir
        .or_else(|| std::env::var_os("K2EYE_DIR").map(PathBuf::from))
        .unwrap_or_else(default_dir);
    let cfg_path = dir.join("config.json");
    let tok_path = dir.join("tokens.json");
    let http = reqwest::Client::builder()
        .timeout(Duration::from_secs(15))
        .build()?;

    match cli.cmd {
        Cmd::Init { printer, force } => {
            if cfg_path.exists() && !force {
                bail!("{} exists (use --force to overwrite)", cfg_path.display());
            }
            fs::create_dir_all(&dir)?;
            let cfg = EyeConfig::for_printer(&printer);
            fs::write(&cfg_path, serde_json::to_vec_pretty(&cfg)?)?;
            println!("wrote {}", cfg_path.display());
        }
        Cmd::Token { sub } => {
            let mut store = TokenStore::load(&tok_path)?;
            match sub {
                TokenCmd::Add { name, scopes } => {
                    let list: Vec<String> = scopes
                        .split(',')
                        .map(|s| s.trim().to_string())
                        .filter(|s| !s.is_empty())
                        .collect();
                    let secret = store.add(&name, list);
                    store.save(&tok_path)?;
                    println!("{secret}");
                }
                TokenCmd::List => {
                    for t in &store.tokens {
                        println!("{:<16} {:<24} {}", t.name, t.scopes.join(","), t.created);
                    }
                }
                TokenCmd::Revoke { name } => {
                    if !store.revoke(&name) {
                        bail!("token {name} not found");
                    }
                    store.save(&tok_path)?;
                    println!("revoked {name}");
                }
            }
        }
        Cmd::Serve => {
            let cfg: EyeConfig = serde_json::from_slice(
                &fs::read(&cfg_path).with_context(|| format!("read {}", cfg_path.display()))?,
            )?;
            let tokens = Arc::new(TokenStore::load(&tok_path)?);
            let listen = cfg.listen.clone();
            let app = router(EyeState { cfg, tokens, http });
            let listener = tokio::net::TcpListener::bind(&listen).await?;
            println!("k2eye listening on http://{listen}");
            axum::serve(listener, app).await?;
        }
        Cmd::Mcp { url, token_file } => {
            let tok = if let Ok(v) = std::env::var("K2EYE_TOKEN") {
                v
            } else if let Some(tf) = token_file {
                fs::read_to_string(tf)?.trim().to_string()
            } else {
                bail!("set K2EYE_TOKEN or pass --token-file");
            };
            let stdin = std::io::stdin();
            let mut stdout = std::io::stdout();
            for line in stdin.lock().lines() {
                let line = line?;
                if line.trim().is_empty() {
                    continue;
                }
                let resp = http
                    .post(format!("{}/mcp", url.trim_end_matches('/')))
                    .bearer_auth(&tok)
                    .body(line)
                    .send()
                    .await?
                    .text()
                    .await?;
                writeln!(stdout, "{resp}")?;
                stdout.flush()?;
            }
        }
        Cmd::Snap { out } => {
            let cfg: EyeConfig = serde_json::from_slice(&fs::read(&cfg_path)?)?;
            let bytes = http.get(&cfg.snapshot_url).send().await?.bytes().await?;
            fs::write(&out, &bytes)?;
            println!("saved {} bytes to {}", bytes.len(), out.display());
        }
        Cmd::Analyze { check } => {
            let cfg: EyeConfig = serde_json::from_slice(&fs::read(&cfg_path)?)?;
            let st: Value = http
                .get(format!("{}/api/status", cfg.k2ctl_url))
                .send()
                .await?
                .json()
                .await?;
            println!(
                "{}",
                serde_json::to_string_pretty(&json!({
                    "check": check,
                    "printer_state": st.pointer("/printer/state"),
                    "job": st.get("job"),
                    "temps": st.get("temps"),
                }))?
            );
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::http::Request;
    use tower::ServiceExt;

    #[test]
    fn token_store_add_authorize_revoke() {
        let mut store = TokenStore::default();
        let secret = store.add("agent", vec!["view".into(), "analyze".into()]);
        assert!(store.authorize(&secret, "view"));
        assert!(store.authorize(&secret, "analyze"));
        assert!(!store.authorize(&secret, "control"));
        assert!(!store.authorize("wrong_token", "view"));
        assert!(store.revoke("agent"));
        assert!(!store.authorize(&secret, "view"));
    }

    #[tokio::test]
    async fn mcp_initialize_and_scope_filter() {
        let mut store = TokenStore::default();
        let view_tok = store.add("viewer", vec!["view".into()]);
        let st = EyeState {
            cfg: EyeConfig::for_printer("192.168.13.215"),
            tokens: Arc::new(store),
            http: reqwest::Client::new(),
        };
        let app = router(st);

        let r = app
            .clone()
            .oneshot(
                Request::post("/mcp")
                    .header(header::AUTHORIZATION, format!("Bearer {view_tok}"))
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from(r#"{"jsonrpc":"2.0","id":1,"method":"tools/list"}"#))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);
        let body = axum::body::to_bytes(r.into_body(), 1024 * 64).await.unwrap();
        let v: Value = serde_json::from_slice(&body).unwrap();
        let names: Vec<&str> = v["result"]["tools"]
            .as_array()
            .unwrap()
            .iter()
            .filter_map(|t| t["name"].as_str())
            .collect();
        assert!(names.contains(&"printer_status"));
        assert!(!names.contains(&"pause_print"));
    }
}
