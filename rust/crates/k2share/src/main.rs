use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Arc, RwLock};

use anyhow::{bail, Result};
use axum::body::Body;
use axum::extract::{Path as AxumPath, State};
use axum::http::{header, StatusCode};
use axum::response::{Html, Response};
use axum::routing::get;
use axum::{Json, Router};
use chrono::Utc;
use clap::{Parser, Subcommand};
use rand::RngCore;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::net::UdpSocket;

#[derive(Debug, Parser)]
#[command(name = "k2share", version, about = "Read-only print status relay and widget server")]
struct Cli {
    #[command(subcommand)]
    cmd: Cmd,
}

#[derive(Debug, Subcommand)]
enum Cmd {
    Serve {
        #[arg(long, default_value = "0.0.0.0:8787")]
        feed: String,
        #[arg(long, default_value = "0.0.0.0:8788")]
        listen: String,
        #[arg(long, default_value = "/var/lib/k2share")]
        data: PathBuf,
        #[arg(long, default_value = "")]
        public_url: String,
    },
    Channel {
        #[command(subcommand)]
        sub: ChannelCmd,
    },
    Version,
}

#[derive(Debug, Subcommand)]
enum ChannelCmd {
    New {
        #[arg(long)]
        name: String,
        #[arg(long)]
        private: bool,
        #[arg(long, default_value = "/var/lib/k2share")]
        data: PathBuf,
    },
    List {
        #[arg(long, default_value = "/var/lib/k2share")]
        data: PathBuf,
    },
    Revoke {
        id: String,
        #[arg(long, default_value = "/var/lib/k2share")]
        data: PathBuf,
    },
    Clear {
        id: String,
        #[arg(long, default_value = "/var/lib/k2share")]
        data: PathBuf,
    },
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Channel {
    pub id: String,
    pub name: String,
    pub private: bool,
    pub secret: String,
    pub created: String,
    #[serde(default)]
    pub status: Option<Value>,
}

#[derive(Clone)]
struct RelayStore {
    path: PathBuf,
    channels: Arc<RwLock<HashMap<String, Channel>>>,
    snapshots: Arc<RwLock<HashMap<String, Vec<u8>>>>,
    public_url: String,
}

impl RelayStore {
    fn open(dir: &Path, public_url: String) -> Result<Self> {
        fs::create_dir_all(dir)?;
        let path = dir.join("channels.json");
        let channels = if path.exists() {
            let bytes = fs::read(&path)?;
            serde_json::from_slice::<HashMap<String, Channel>>(&bytes).unwrap_or_default()
        } else {
            HashMap::new()
        };
        Ok(Self {
            path,
            channels: Arc::new(RwLock::new(channels)),
            snapshots: Arc::new(RwLock::new(HashMap::new())),
            public_url,
        })
    }

    fn save(&self) -> Result<()> {
        let g = self.channels.read().unwrap();
        let tmp = self.path.with_extension("tmp");
        fs::write(&tmp, serde_json::to_vec_pretty(&*g)?)?;
        fs::rename(&tmp, &self.path)?;
        Ok(())
    }

    fn create(&self, name: &str, private: bool) -> Result<Channel> {
        let mut id_bytes = [0u8; 6];
        let mut sec_bytes = [0u8; 16];
        rand::thread_rng().fill_bytes(&mut id_bytes);
        rand::thread_rng().fill_bytes(&mut sec_bytes);
        let ch = Channel {
            id: hex::encode(id_bytes),
            name: name.into(),
            private,
            secret: hex::encode(sec_bytes),
            created: Utc::now().to_rfc3339(),
            status: None,
        };
        self.channels
            .write()
            .unwrap()
            .insert(ch.id.clone(), ch.clone());
        self.save()?;
        Ok(ch)
    }

    fn revoke(&self, id: &str) -> Result<bool> {
        let removed = self.channels.write().unwrap().remove(id).is_some();
        self.snapshots.write().unwrap().remove(id);
        if removed {
            self.save()?;
        }
        Ok(removed)
    }

    fn clear(&self, id: &str) -> Result<bool> {
        let mut g = self.channels.write().unwrap();
        if let Some(ch) = g.get_mut(id) {
            ch.status = None;
            drop(g);
            self.snapshots.write().unwrap().remove(id);
            self.save()?;
            Ok(true)
        } else {
            Ok(false)
        }
    }
}

fn router(store: RelayStore) -> Router {
    Router::new()
        .route("/healthz", get(|| async { "ok\n" }))
        .route("/c/:id/status.json", get(get_channel_status))
        .route("/c/:id/camera.jpg", get(get_channel_camera))
        .route("/widget/:id", get(get_widget))
        .with_state(store)
}

async fn get_channel_status(
    State(st): State<RelayStore>,
    AxumPath(id): AxumPath<String>,
) -> Result<Json<Value>, StatusCode> {
    let g = st.channels.read().unwrap();
    let ch = g.get(&id).ok_or(StatusCode::NOT_FOUND)?;
    Ok(Json(json!({
        "id": ch.id,
        "name": ch.name,
        "status": ch.status,
    })))
}

async fn get_channel_camera(
    State(st): State<RelayStore>,
    AxumPath(id): AxumPath<String>,
) -> Result<Response<Body>, StatusCode> {
    let g = st.snapshots.read().unwrap();
    let bytes = g.get(&id).cloned().ok_or(StatusCode::NOT_FOUND)?;
    Ok(Response::builder()
        .status(StatusCode::OK)
        .header(header::CONTENT_TYPE, "image/jpeg")
        .header(header::CACHE_CONTROL, "no-store")
        .body(Body::from(bytes))
        .unwrap())
}

async fn get_widget(
    State(st): State<RelayStore>,
    AxumPath(id): AxumPath<String>,
) -> Result<Html<String>, StatusCode> {
    let g = st.channels.read().unwrap();
    let ch = g.get(&id).ok_or(StatusCode::NOT_FOUND)?;
    let base = st.public_url.trim_end_matches('/');
    let html = format!(
        "<!doctype html><html><head><meta charset='utf-8'><title>{}</title></head>\
        <body style='font-family:sans-serif;background:#111;color:#eee;padding:16px'>\
        <h2>{}</h2><pre id='st'>Loading...</pre>\
        <script>setInterval(async()=>{{const r=await fetch('{}/c/{}/status.json');\
        if(r.ok){{document.getElementById('st').textContent=JSON.stringify(await r.json(),null,2)}}}},3000)</script>\
        </body></html>",
        ch.name, ch.name, base, ch.id
    );
    Ok(Html(html))
}

#[tokio::main]
async fn main() -> Result<()> {
    let cli = Cli::parse();
    match cli.cmd {
        Cmd::Version => {
            println!("k2share {}", env!("CARGO_PKG_VERSION"));
        }
        Cmd::Channel { sub } => match sub {
            ChannelCmd::New { name, private, data } => {
                let st = RelayStore::open(&data, String::new())?;
                let ch = st.create(&name, private)?;
                println!("{}", serde_json::to_string_pretty(&ch)?);
            }
            ChannelCmd::List { data } => {
                let st = RelayStore::open(&data, String::new())?;
                for ch in st.channels.read().unwrap().values() {
                    println!("{} {} private={}", ch.id, ch.name, ch.private);
                }
            }
            ChannelCmd::Revoke { id, data } => {
                let st = RelayStore::open(&data, String::new())?;
                if !st.revoke(&id)? {
                    bail!("channel {id} not found");
                }
                println!("revoked {id}");
            }
            ChannelCmd::Clear { id, data } => {
                let st = RelayStore::open(&data, String::new())?;
                if !st.clear(&id)? {
                    bail!("channel {id} not found");
                }
                println!("cleared {id}");
            }
        },
        Cmd::Serve {
            feed,
            listen,
            data,
            public_url,
        } => {
            let store = RelayStore::open(&data, public_url)?;
            let feed_store = store.clone();
            let udp = UdpSocket::bind(&feed).await?;
            tokio::spawn(async move {
                let mut buf = vec![0u8; 65_535];
                while let Ok((n, _)) = udp.recv_from(&mut buf).await {
                    if let Ok(v) = serde_json::from_slice::<Value>(&buf[..n]) {
                        if let Some(id) = v.get("channel_id").and_then(|s| s.as_str()) {
                            let mut g = feed_store.channels.write().unwrap();
                            if let Some(ch) = g.get_mut(id) {
                                ch.status = v.get("status").cloned();
                            }
                        }
                    }
                }
            });
            let app = router(store);
            let listener = tokio::net::TcpListener::bind(&listen).await?;
            println!("k2share web={listen} feed={feed}");
            axum::serve(listener, app).await?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::http::Request;
    use tower::ServiceExt;

    #[tokio::test]
    async fn channel_crud_and_http_routes() {
        let dir = std::env::temp_dir().join(format!("k2share-test-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        let st = RelayStore::open(&dir, String::new()).unwrap();
        let ch = st.create("k2", false).unwrap();
        assert_eq!(ch.name, "k2");

        let app = router(st.clone());
        let r_status = app
            .clone()
            .oneshot(
                Request::get(format!("/c/{}/status.json", ch.id))
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_status.status(), StatusCode::OK);

        let r_widget = app
            .oneshot(
                Request::get(format!("/widget/{}", ch.id))
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_widget.status(), StatusCode::OK);

        assert!(st.revoke(&ch.id).unwrap());
        let _ = fs::remove_dir_all(&dir);
    }
}
