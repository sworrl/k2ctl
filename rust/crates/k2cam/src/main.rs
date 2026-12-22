mod h264;
mod hub;
mod moonraker;
mod rtsp;
mod screen;
mod snapshot;
mod timelapse;
mod v4l2;
mod webrtc_srv;

use std::collections::VecDeque;
use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::atomic::{AtomicIsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use axum::body::{Body, Bytes};
use axum::extract::{ConnectInfo, Path as AxumPath, Query, State};
use axum::http::{header, StatusCode};
use axum::response::IntoResponse;
use axum::routing::{delete, get, post};
use axum::{Json, Router};
use clap::Parser;
use futures_util::stream;
use hub::Hub;
use moonraker::{MoonrakerAgent, MoonrakerConfig};
use rtsp::RtspServer;
use screen::{ScreenConfig, ScreenFeed};
use serde::Deserialize;
use serde_json::{json, Value};
use snapshot::Snapshotter;
use timelapse::{TimelapseConfig, TimelapseManager};
use tokio::sync::watch;
use tower_http::cors::CorsLayer;
use v4l2::CameraRunner;
use webrtc_srv::{
    decode_b64_flexible, encode_b64, AnswerError, SdpJson, WebRtcConfig, WebRtcServer,
};

const VERSION: &str = env!("CARGO_PKG_VERSION");
const MAX_OFFER_BYTES: usize = 128 << 10;

#[derive(Debug, Clone, Deserialize)]
struct FileConfig {
    #[serde(default)]
    listen: Option<String>,
    #[serde(default)]
    devices: Option<Vec<String>>,
    #[serde(default)]
    width: Option<u32>,
    #[serde(default)]
    height: Option<u32>,
    #[serde(default)]
    fps: Option<u32>,
    #[serde(default)]
    file: Option<String>,
    #[serde(default)]
    rtsp: Option<String>,
    #[serde(default)]
    ffmpeg: Option<String>,
    #[serde(default)]
    screen: Option<bool>,
    #[serde(default)]
    screen_smooth_cpu_cap: Option<f64>,
    #[serde(default)]
    timelapse_dir: Option<String>,
    #[serde(default)]
    timelapse_fps: Option<u32>,
    #[serde(default)]
    timelapse_keep_raw: Option<bool>,
    #[serde(default)]
    timelapse_min_free_mb: Option<u64>,
    #[serde(default)]
    moonraker_url: Option<String>,
    #[serde(default)]
    moonraker_api_key: Option<String>,
    #[serde(default)]
    auto_timelapse: Option<bool>,
    #[serde(default)]
    layer_frames: Option<bool>,
    #[serde(default)]
    render_on_cancel: Option<bool>,
    #[serde(default)]
    http_max_streams: Option<isize>,
    #[serde(default)]
    webrtc_max_sessions: Option<usize>,
    #[serde(default)]
    webrtc_connect_timeout_s: Option<u64>,
}

#[derive(Debug, Clone)]
struct EffectiveConfig {
    device: String,
    file: String,
    width: u32,
    height: u32,
    fps: u32,
    http: String,
    rtsp: String,
    ffmpeg: String,
    screen_enabled: bool,
    screen_smooth_cpu_cap: f64,
    timelapse_dir: String,
    timelapse_fps: u32,
    timelapse_keep_raw: bool,
    timelapse_min_free_mb: u64,
    moonraker_url: String,
    moonraker_api_key: String,
    auto_timelapse: bool,
    layer_frames: bool,
    render_on_cancel: bool,
    max_streams: isize,
    webrtc_max_sessions: usize,
    webrtc_connect_timeout_s: u64,
}

impl Default for EffectiveConfig {
    fn default() -> Self {
        Self {
            device: "auto".into(),
            file: String::new(),
            width: 1280,
            height: 720,
            fps: 30,
            http: ":8000".into(),
            rtsp: ":8554".into(),
            ffmpeg: "/usr/bin/ffmpeg".into(),
            screen_enabled: true,
            screen_smooth_cpu_cap: 85.0,
            timelapse_dir: "/mnt/UDISK/timelapse".into(),
            timelapse_fps: 30,
            timelapse_keep_raw: false,
            timelapse_min_free_mb: 200,
            moonraker_url: "ws://127.0.0.1:7125/websocket".into(),
            moonraker_api_key: String::new(),
            auto_timelapse: true,
            layer_frames: true,
            render_on_cancel: true,
            max_streams: 4,
            webrtc_max_sessions: 8,
            webrtc_connect_timeout_s: 15,
        }
    }
}

fn load_effective_config(cli: &Cli) -> EffectiveConfig {
    let mut cfg = EffectiveConfig::default();
    if let Ok(raw) = std::fs::read_to_string(&cli.config) {
        match serde_json::from_str::<FileConfig>(&raw) {
            Ok(fc) => {
                if let Some(v) = fc.listen {
                    cfg.http = v;
                }
                if let Some(devs) = fc.devices {
                    if let Some(first) = devs.first() {
                        cfg.device = first.clone();
                    }
                }
                if let Some(v) = fc.width {
                    cfg.width = v;
                }
                if let Some(v) = fc.height {
                    cfg.height = v;
                }
                if let Some(v) = fc.fps {
                    cfg.fps = v;
                }
                if let Some(v) = fc.file {
                    cfg.file = v;
                }
                if let Some(v) = fc.rtsp {
                    cfg.rtsp = v;
                }
                if let Some(v) = fc.ffmpeg {
                    if !v.is_empty() && v != "auto" {
                        cfg.ffmpeg = v;
                    }
                }
                if let Some(v) = fc.screen {
                    cfg.screen_enabled = v;
                }
                if let Some(v) = fc.screen_smooth_cpu_cap {
                    if v > 0.0 {
                        cfg.screen_smooth_cpu_cap = v;
                    }
                }
                if let Some(v) = fc.timelapse_dir {
                    cfg.timelapse_dir = v;
                }
                if let Some(v) = fc.timelapse_fps {
                    cfg.timelapse_fps = v;
                }
                if let Some(v) = fc.timelapse_keep_raw {
                    cfg.timelapse_keep_raw = v;
                }
                if let Some(v) = fc.timelapse_min_free_mb {
                    cfg.timelapse_min_free_mb = v;
                }
                if let Some(v) = fc.moonraker_url {
                    cfg.moonraker_url = v;
                }
                if let Some(v) = fc.moonraker_api_key {
                    cfg.moonraker_api_key = v;
                }
                if let Some(v) = fc.auto_timelapse {
                    cfg.auto_timelapse = v;
                }
                if let Some(v) = fc.layer_frames {
                    cfg.layer_frames = v;
                }
                if let Some(v) = fc.render_on_cancel {
                    cfg.render_on_cancel = v;
                }
                if let Some(v) = fc.http_max_streams {
                    cfg.max_streams = v;
                }
                if let Some(v) = fc.webrtc_max_sessions {
                    cfg.webrtc_max_sessions = v;
                }
                if let Some(v) = fc.webrtc_connect_timeout_s {
                    cfg.webrtc_connect_timeout_s = v;
                }
            }
            Err(e) => tracing::warn!("config {} parse error: {e}", cli.config.display()),
        }
    }
    if let Some(v) = &cli.device {
        cfg.device = v.clone();
    }
    if let Some(v) = &cli.file {
        cfg.file = v.clone();
    }
    if let Some(v) = cli.width {
        cfg.width = v;
    }
    if let Some(v) = cli.height {
        cfg.height = v;
    }
    if let Some(v) = cli.fps {
        cfg.fps = v;
    }
    if let Some(v) = &cli.http {
        cfg.http = v.clone();
    }
    if let Some(v) = &cli.rtsp {
        cfg.rtsp = v.clone();
    }
    if let Some(v) = &cli.ffmpeg {
        cfg.ffmpeg = v.clone();
    }
    if let Some(v) = &cli.timelapse_dir {
        cfg.timelapse_dir = v.clone();
    }
    if let Some(v) = cli.timelapse_fps {
        cfg.timelapse_fps = v;
    }
    if let Some(v) = &cli.moonraker {
        cfg.moonraker_url = v.clone();
    }
    if let Some(v) = cli.max_streams {
        cfg.max_streams = v;
    }
    cfg
}

#[derive(Parser)]
#[command(name = "k2cam", about = "OpenK2 H.264 V4L2 camera, WebRTC, RTSP & timelapse daemon")]
struct Cli {
    #[arg(long = "config", default_value = "/mnt/UDISK/openk2/etc/k2cam.json")]
    config: PathBuf,
    #[arg(long = "device")]
    device: Option<String>,
    #[arg(long = "file")]
    file: Option<String>,
    #[arg(long = "width")]
    width: Option<u32>,
    #[arg(long = "height")]
    height: Option<u32>,
    #[arg(long = "fps")]
    fps: Option<u32>,
    #[arg(long = "http", alias = "listen")]
    http: Option<String>,
    #[arg(long = "rtsp")]
    rtsp: Option<String>,
    #[arg(long = "ffmpeg")]
    ffmpeg: Option<String>,
    #[arg(long = "timelapse-dir")]
    timelapse_dir: Option<String>,
    #[arg(long = "timelapse-fps")]
    timelapse_fps: Option<u32>,
    #[arg(long = "moonraker")]
    moonraker: Option<String>,
    #[arg(long = "max-streams")]
    max_streams: Option<isize>,
    #[arg(long = "version")]
    version: bool,
}

struct FrameCache {
    entries: Mutex<VecDeque<((String, usize, u32), Vec<u8>)>>,
    work: tokio::sync::Semaphore,
}

impl FrameCache {
    fn new() -> Self {
        Self {
            entries: Mutex::new(VecDeque::new()),
            work: tokio::sync::Semaphore::new(1),
        }
    }

    fn get(&self, key: &(String, usize, u32)) -> Option<Vec<u8>> {
        let mut q = self.entries.lock().unwrap();
        let pos = q.iter().position(|(k, _)| k == key)?;
        let item = q.remove(pos)?;
        let bytes = item.1.clone();
        q.push_back(item);
        Some(bytes)
    }

    fn put(&self, key: (String, usize, u32), jpg: Vec<u8>) {
        let mut q = self.entries.lock().unwrap();
        if let Some(pos) = q.iter().position(|(k, _)| k == &key) {
            q.remove(pos);
        }
        q.push_back((key, jpg));
        while q.len() > 8 {
            q.pop_front();
        }
    }
}

#[derive(Clone)]
struct AppState {
    started: Instant,
    hub: Arc<Hub>,
    cam: CameraRunner,
    snap: Snapshotter,
    screen: Option<Arc<ScreenFeed>>,
    tl: Arc<TimelapseManager>,
    moonraker: Option<Arc<MoonrakerAgent>>,
    rtsp: Arc<RtspServer>,
    webrtc: Arc<WebRtcServer>,
    streams: Arc<AtomicIsize>,
    frame_cache: Arc<FrameCache>,
    max_streams: isize,
}

fn build_router(state: AppState) -> Router {
    Router::new()
        .route("/", get(index))
        .route("/status", get(status))
        .route("/snapshot.h264", get(snap_h264))
        .route("/snapshot.jpg", get(snap_jpg))
        .route("/snapshot", get(snap_jpg))
        .route("/stream.h264", get(stream_h264))
        .route("/timelapse", get(tl_status))
        .route("/timelapse/start", post(tl_start))
        .route("/timelapse/frame", post(tl_frame))
        .route("/timelapse/finish", post(tl_finish))
        .route("/timelapse/cancel", post(tl_cancel))
        .route("/timelapse/files/:name", get(tl_file))
        .route("/timelapse/frames", get(tl_frames))
        .route("/timelapse/frame/:n", get(tl_frame_get))
        .route("/screen/frame", get(screen_frame))
        .route("/screen/stream", get(screen_stream))
        .route("/call/webrtc_local", post(webrtc_compat))
        .route("/whep", post(webrtc_whep_create))
        .route("/whep/:id", delete(webrtc_whep_delete))
        .layer(CorsLayer::permissive())
        .with_state(state)
}

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    let cli = Cli::parse();
    if cli.version {
        println!("k2cam {VERSION} (rust)");
        return Ok(());
    }
    let filter = tracing_subscriber::EnvFilter::try_from_default_env()
        .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info"));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    let cfg = load_effective_config(&cli);
    let hub = Hub::new();
    let cam = CameraRunner::new(
        cfg.device.clone(),
        cfg.file.clone(),
        cfg.width,
        cfg.height,
        cfg.fps,
        Arc::clone(&hub),
    );
    let snap = Snapshotter::new(&cfg.ffmpeg, Arc::clone(&hub));
    let screen = if cfg.screen_enabled {
        Some(Arc::new(ScreenFeed::with_config(
            ScreenConfig {
                ffmpeg: cfg.ffmpeg.clone(),
                smooth_cap: cfg.screen_smooth_cpu_cap,
                max_w: cfg.width as u16,
                max_h: cfg.height as u16,
                ..Default::default()
            },
            Arc::clone(&hub),
        )))
    } else {
        None
    };
    let tl_dir = PathBuf::from(&cfg.timelapse_dir);
    let tl = TimelapseManager::new(
        TimelapseConfig {
            dir: tl_dir.clone(),
            work_dir: tl_dir.join(".k2cam"),
            fps: cfg.timelapse_fps,
            keep_raw: cfg.timelapse_keep_raw,
            min_free_mb: cfg.timelapse_min_free_mb,
            width: cfg.width,
            height: cfg.height,
            ffmpeg: cfg.ffmpeg.clone(),
            ..Default::default()
        },
        Arc::clone(&hub),
    );
    let moonraker = if !cfg.moonraker_url.is_empty() && cfg.moonraker_url != "off" {
        Some(MoonrakerAgent::new(
            MoonrakerConfig {
                url: cfg.moonraker_url.clone(),
                api_key: cfg.moonraker_api_key.clone(),
                auto_timelapse: cfg.auto_timelapse,
                layer_frames: cfg.layer_frames,
                render_on_cancel: cfg.render_on_cancel,
                version: VERSION.into(),
            },
            Arc::clone(&tl),
        ))
    } else {
        None
    };
    let rtsp_addr = if cfg.rtsp == "off" {
        String::new()
    } else if cfg.rtsp.starts_with(':') {
        format!("0.0.0.0{}", cfg.rtsp)
    } else {
        cfg.rtsp.clone()
    };
    let rtsp = RtspServer::new(rtsp_addr, Arc::clone(&hub));
    let webrtc = WebRtcServer::new(
        WebRtcConfig {
            max_sessions: cfg.webrtc_max_sessions,
            connect_timeout_s: cfg.webrtc_connect_timeout_s,
            ..Default::default()
        },
        Arc::clone(&hub),
    )?;

    let (sd_tx, sd_rx) = watch::channel(false);

    let cam_bg = cam.clone();
    let sd_cam = sd_rx.clone();
    let cam_task = tokio::spawn(async move {
        cam_bg.run(sd_cam).await;
    });

    let rtsp_bg = Arc::clone(&rtsp);
    let sd_rtsp = sd_rx.clone();
    let rtsp_task = tokio::spawn(async move {
        if !rtsp_bg.addr.is_empty() {
            rtsp_bg.run(sd_rtsp).await;
        }
    });

    let mr_bg = moonraker.clone();
    let sd_mr = sd_rx.clone();
    let mr_task = tokio::spawn(async move {
        if let Some(agent) = mr_bg {
            agent.run(sd_mr).await;
        }
    });

    let app_state = AppState {
        started: Instant::now(),
        hub,
        cam,
        snap,
        screen: screen.clone(),
        tl,
        moonraker,
        rtsp,
        webrtc: Arc::clone(&webrtc),
        streams: Arc::new(AtomicIsize::new(0)),
        frame_cache: Arc::new(FrameCache::new()),
        max_streams: cfg.max_streams,
    };

    let http_addr: SocketAddr = if cfg.http.starts_with(':') {
        format!("0.0.0.0{}", cfg.http)
    } else {
        cfg.http.clone()
    }
    .parse()?;

    let listener = tokio::net::TcpListener::bind(http_addr).await?;
    tracing::info!("k2cam {VERSION} (rust) listening on {http_addr} ({}x{}@{}fps)", cfg.width, cfg.height, cfg.fps);
    axum::serve(
        listener,
        build_router(app_state).into_make_service_with_connect_info::<SocketAddr>(),
    )
    .with_graceful_shutdown(async move {
        let _ = tokio::signal::ctrl_c().await;
        let _ = sd_tx.send(true);
    })
    .await?;

    if let Some(sf) = &screen {
        sf.close_all();
    }
    webrtc.close_all().await;
    let _ = tokio::join!(cam_task, rtsp_task, mr_task);
    Ok(())
}

async fn index() -> &'static str {
    concat!(
        "k2cam (rust)\n",
        "GET  /status\n",
        "GET  /snapshot.h264\n",
        "GET  /snapshot.jpg\n",
        "GET  /stream.h264\n",
        "POST /call/webrtc_local\n",
        "POST /whep\n",
        "DEL  /whep/:id\n",
        "GET  /timelapse\n",
        "POST /timelapse/{start,frame,finish,cancel}\n",
        "GET  /screen/frame?w=&h=[&mode=]\n",
        "GET  /screen/stream?w=&h=&fps=[&mode=]\n",
    )
}

async fn status(State(st): State<AppState>) -> Json<Value> {
    let hs = st.hub.stats();
    let (jpeg_ok, jpeg_note) = st.snap.jpeg_available();
    let mut out = json!({
        "version": VERSION,
        "impl": "rust",
        "uptime_s": st.started.elapsed().as_secs(),
        "camera": st.cam.state(),
        "stream": {
            "frames": hs.frames,
            "bytes": hs.bytes,
            "gen": hs.gen,
        },
        "webrtc": {
            "stats": st.webrtc.stats(),
            "sessions": st.webrtc.sessions(),
        },
        "rtsp": {
            "enabled": !st.rtsp.addr.is_empty(),
            "readers": st.rtsp.readers.load(Ordering::Relaxed),
        },
        "http_h264": {
            "clients": st.streams.load(Ordering::Relaxed),
            "max": st.max_streams,
        },
        "subscribers": hs.subscribers,
        "snapshot": {
            "h264": "/snapshot.h264",
            "jpeg": jpeg_ok,
            "jpeg_note": jpeg_note,
        },
        "timelapse": st.tl.status(),
    });
    if let Some(mr) = &st.moonraker {
        out["moonraker"] = serde_json::to_value(mr.status()).unwrap_or(Value::Null);
    }
    if let Some(sf) = &st.screen {
        out["screen"] = json!({ "decoders": sf.decoders() });
    }
    Json(out)
}

async fn snap_h264(State(st): State<AppState>) -> impl IntoResponse {
    match st.snap.h264() {
        Some(bytes) => (
            StatusCode::OK,
            [
                (header::CONTENT_TYPE, "video/h264"),
                (header::CACHE_CONTROL, "no-store"),
            ],
            bytes,
        )
            .into_response(),
        None => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": "no keyframe yet"})),
        )
            .into_response(),
    }
}

async fn snap_jpg(State(st): State<AppState>) -> impl IntoResponse {
    match st.snap.jpeg().await {
        Ok(bytes) => (
            StatusCode::OK,
            [
                (header::CONTENT_TYPE, "image/jpeg"),
                (header::CACHE_CONTROL, "no-store"),
            ],
            bytes,
        )
            .into_response(),
        Err(e) => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": e.to_string()})),
        )
            .into_response(),
    }
}

struct StreamGuard(Arc<AtomicIsize>);
impl Drop for StreamGuard {
    fn drop(&mut self) {
        self.0.fetch_sub(1, Ordering::Relaxed);
    }
}

async fn stream_h264(State(st): State<AppState>) -> impl IntoResponse {
    let cur = st.streams.fetch_add(1, Ordering::Relaxed) + 1;
    if cur > st.max_streams {
        st.streams.fetch_sub(1, Ordering::Relaxed);
        return (
            StatusCode::SERVICE_UNAVAILABLE,
            "too many stream clients",
        )
            .into_response();
    }
    let guard = StreamGuard(Arc::clone(&st.streams));
    let rx = st.hub.subscribe();
    let initial = st.hub.last_keyframe();

    let s = futures_util::stream::unfold(
        (guard, initial, rx, false),
        |mut state| async move {
            if !state.3 {
                state.3 = true;
                if let Some(kf) = state.1.take() {
                    let mut buf = kf.annex_b();
                    buf.extend_from_slice(&[0, 0, 0, 1, 0x09, 0xf0]);
                    return Some((Ok::<Vec<u8>, std::io::Error>(buf), state));
                }
            }
            loop {
                match state.2.recv().await {
                    Ok(f) => {
                        let mut buf = f.annex_b();
                        buf.extend_from_slice(&[0, 0, 0, 1, 0x09, 0xf0]);
                        return Some((Ok::<Vec<u8>, std::io::Error>(buf), state));
                    }
                    Err(tokio::sync::broadcast::error::RecvError::Lagged(_)) => continue,
                    Err(_) => return None,
                }
            }
        },
    );

    (
        StatusCode::OK,
        [
            (header::CONTENT_TYPE, "video/h264"),
            (header::CACHE_CONTROL, "no-store"),
        ],
        Body::from_stream(s),
    )
        .into_response()
}

#[derive(Deserialize)]
struct StartQuery {
    #[serde(default)]
    name: String,
}

async fn tl_status(State(st): State<AppState>) -> Json<Value> {
    Json(json!({
        "status": st.tl.status(),
        "dir": st.tl.dir(),
        "files": st.tl.files(),
    }))
}

async fn tl_start(State(st): State<AppState>, Query(q): Query<StartQuery>) -> impl IntoResponse {
    match st.tl.start(&q.name).await {
        Ok(()) => {
            let s = st.tl.status();
            if let Some(mr) = &st.moonraker {
                mr.send_event("timelapse", serde_json::to_value(&s).unwrap_or(Value::Null));
            }
            (StatusCode::OK, Json(json!({"status": s}))).into_response()
        }
        Err(e) => (
            StatusCode::CONFLICT,
            Json(json!({"error": e.to_string(), "status": st.tl.status()})),
        )
            .into_response(),
    }
}

async fn tl_frame(State(st): State<AppState>) -> impl IntoResponse {
    match st.tl.frame("http").await {
        Ok(()) => (StatusCode::OK, Json(json!({"status": st.tl.status()}))).into_response(),
        Err(e) => (
            StatusCode::CONFLICT,
            Json(json!({"error": e.to_string(), "status": st.tl.status()})),
        )
            .into_response(),
    }
}

async fn tl_finish(State(st): State<AppState>) -> impl IntoResponse {
    match st.tl.finish().await {
        Ok(res) => {
            if let Some(mr) = &st.moonraker {
                mr.send_event("timelapse", json!({"rendered": &res}));
            }
            (
                StatusCode::OK,
                Json(json!({"result": res, "status": st.tl.status()})),
            )
                .into_response()
        }
        Err(e) => (
            StatusCode::CONFLICT,
            Json(json!({"error": e.to_string(), "status": st.tl.status()})),
        )
            .into_response(),
    }
}

async fn tl_cancel(State(st): State<AppState>) -> impl IntoResponse {
    match st.tl.cancel() {
        Ok(()) => {
            let s = st.tl.status();
            if let Some(mr) = &st.moonraker {
                mr.send_event("timelapse", serde_json::to_value(&s).unwrap_or(Value::Null));
            }
            (StatusCode::OK, Json(json!({"status": s}))).into_response()
        }
        Err(e) => (
            StatusCode::CONFLICT,
            Json(json!({"error": e.to_string(), "status": st.tl.status()})),
        )
            .into_response(),
    }
}

async fn tl_file(State(st): State<AppState>, AxumPath(name): AxumPath<String>) -> impl IntoResponse {
    if name.contains('/') || name.contains("..") || !name.ends_with(".mp4") {
        return StatusCode::NOT_FOUND.into_response();
    }
    let full = st.tl.dir().join(&name);
    match tokio::fs::read(&full).await {
        Ok(bytes) => (StatusCode::OK, [(header::CONTENT_TYPE, "video/mp4")], bytes).into_response(),
        Err(_) => StatusCode::NOT_FOUND.into_response(),
    }
}

#[derive(Deserialize)]
struct TlFrameQuery {
    #[serde(default)]
    w: u32,
}

async fn tl_frames(State(st): State<AppState>) -> Json<Value> {
    Json(serde_json::to_value(st.tl.progress()).unwrap_or(Value::Null))
}

async fn tl_frame_get(
    State(st): State<AppState>,
    AxumPath(spec): AxumPath<String>,
    Query(q): Query<TlFrameQuery>,
) -> impl IntoResponse {
    let (idx_str, want_jpg) = if let Some(s) = spec.strip_suffix(".jpg") {
        (s, true)
    } else if let Some(s) = spec.strip_suffix(".h264") {
        (s, false)
    } else {
        (spec.as_str(), false)
    };
    let (idx, h264) = if idx_str == "latest" {
        match st.tl.read_latest_frame_h264() {
            Some(pair) => pair,
            None => return StatusCode::NOT_FOUND.into_response(),
        }
    } else {
        let Ok(n) = idx_str.parse::<usize>() else {
            return StatusCode::BAD_REQUEST.into_response();
        };
        match st.tl.read_frame_h264(n) {
            Some(b) => (n, b),
            None => return StatusCode::NOT_FOUND.into_response(),
        }
    };
    if !want_jpg {
        return (StatusCode::OK, [(header::CONTENT_TYPE, "video/h264")], h264).into_response();
    }

    let width = if q.w >= 16 && q.w <= 1280 {
        q.w & !1
    } else {
        0
    };
    let job_name = st.tl.status().name;
    let cache_key = (job_name, idx, width);
    if let Some(cached) = st.frame_cache.get(&cache_key) {
        return (
            StatusCode::OK,
            [
                (header::CONTENT_TYPE, "image/jpeg"),
                (header::CACHE_CONTROL, "no-store"),
            ],
            cached,
        )
            .into_response();
    }

    let ffmpeg = &st.snap.ffmpeg;
    if ffmpeg.is_empty() || !std::path::Path::new(ffmpeg).exists() {
        return (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": "ffmpeg unavailable"})),
        )
            .into_response();
    }

    let _permit = match st.frame_cache.work.acquire().await {
        Ok(p) => p,
        Err(_) => return StatusCode::SERVICE_UNAVAILABLE.into_response(),
    };
    // Re-check cache after acquiring single-decode lock
    if let Some(cached) = st.frame_cache.get(&cache_key) {
        return (
            StatusCode::OK,
            [
                (header::CONTENT_TYPE, "image/jpeg"),
                (header::CACHE_CONTROL, "no-store"),
            ],
            cached,
        )
            .into_response();
    }

    let mut cmd = tokio::process::Command::new(ffmpeg);
    cmd.args([
        "-hide_banner",
        "-loglevel",
        "error",
        "-threads",
        "1",
        "-f",
        "h264",
        "-i",
        "pipe:0",
        "-frames:v",
        "1",
    ]);
    if width > 0 {
        cmd.args(["-vf", &format!("scale={width}:-2")]);
    }
    cmd.args([
        "-f",
        "image2pipe",
        "-vcodec",
        "mjpeg",
        "-q:v",
        "5",
        "pipe:1",
    ])
    .stdin(std::process::Stdio::piped())
    .stdout(std::process::Stdio::piped())
    .stderr(std::process::Stdio::piped());

    let mut child = match cmd.spawn() {
        Ok(c) => {
            if let Some(pid) = c.id() {
                timelapse::low_priority(pid);
            }
            c
        }
        Err(e) => {
            return (
                StatusCode::SERVICE_UNAVAILABLE,
                Json(json!({"error": e.to_string()})),
            )
                .into_response();
        }
    };
    if let Some(mut stdin) = child.stdin.take() {
        use tokio::io::AsyncWriteExt;
        let _ = stdin.write_all(&h264).await;
        let _ = stdin.shutdown().await;
    }
    match child.wait_with_output().await {
        Ok(out) if out.status.success() && !out.stdout.is_empty() => {
            st.frame_cache.put(cache_key, out.stdout.clone());
            (
                StatusCode::OK,
                [
                    (header::CONTENT_TYPE, "image/jpeg"),
                    (header::CACHE_CONTROL, "no-store"),
                ],
                out.stdout,
            )
                .into_response()
        }
        _ => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": "ffmpeg timelapse frame decode failed"})),
        )
            .into_response(),
    }
}

#[derive(Deserialize)]
struct ScreenQuery {
    #[serde(default)]
    w: u16,
    #[serde(default)]
    h: u16,
    #[serde(default)]
    fps: u32,
    #[serde(default)]
    mode: String,
}

async fn screen_frame(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(st): State<AppState>,
    Query(q): Query<ScreenQuery>,
) -> impl IntoResponse {
    if !addr.ip().is_loopback() {
        return (
            StatusCode::FORBIDDEN,
            Json(json!({"error": "screen feed is local only (127.0.0.1)"})),
        )
            .into_response();
    }
    let Some(sf) = &st.screen else {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({"error": "screen feed disabled"})),
        )
            .into_response();
    };
    let Ok((w, h, mode)) = sf.validate(q.w, q.h, &q.mode) else {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({"error": "invalid w/h/mode"})),
        )
            .into_response();
    };
    match sf.decode_bgra_frame(w, h, &mode).await {
        Ok(fr) => (
            StatusCode::OK,
            [
                ("Content-Type".to_string(), "application/octet-stream".to_string()),
                ("Cache-Control".to_string(), "no-store".to_string()),
                ("X-Width".to_string(), fr.w.to_string()),
                ("X-Height".to_string(), fr.h.to_string()),
                ("X-Pixel-Format".to_string(), "BGRA".to_string()),
                ("X-Frame-Seq".to_string(), fr.seq.to_string()),
            ],
            fr.pix.clone(),
        )
            .into_response(),
        Err(e) => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": e.to_string()})),
        )
            .into_response(),
    }
}

async fn screen_stream(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(st): State<AppState>,
    Query(q): Query<ScreenQuery>,
) -> impl IntoResponse {
    if !addr.ip().is_loopback() {
        return (
            StatusCode::FORBIDDEN,
            Json(json!({"error": "screen feed is local only (127.0.0.1)"})),
        )
            .into_response();
    }
    let Some(sf) = &st.screen else {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({"error": "screen feed disabled"})),
        )
            .into_response();
    };
    let Ok((w, h, mode)) = sf.validate(q.w, q.h, &q.mode) else {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({"error": "invalid w/h/mode"})),
        )
            .into_response();
    };
    let fps = if q.fps == 0 { 30 } else { q.fps.min(30) };
    match Arc::clone(sf).stream_bgra(w, h, fps, mode) {
        Ok(rx) => {
            let body_stream = stream::unfold(rx, |mut r| async move {
                r.recv().await.map(|item| (item, r))
            });
            (
                StatusCode::OK,
                [
                    (header::CONTENT_TYPE, "application/x-k2cam-bgra-stream"),
                    (header::CACHE_CONTROL, "no-store"),
                ],
                Body::from_stream(body_stream),
            )
                .into_response()
        }
        Err(e) => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": e.to_string()})),
        )
            .into_response(),
    }
}

fn answer_err_response(err: AnswerError) -> axum::response::Response {
    let status = match err {
        AnswerError::Busy(_) => StatusCode::SERVICE_UNAVAILABLE,
        AnswerError::BadOffer(_) => StatusCode::BAD_REQUEST,
        AnswerError::Internal(_) => StatusCode::INTERNAL_SERVER_ERROR,
    };
    (status, err.to_string()).into_response()
}

async fn webrtc_compat(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(st): State<AppState>,
    body: Bytes,
) -> impl IntoResponse {
    if body.len() > MAX_OFFER_BYTES {
        return (StatusCode::BAD_REQUEST, "offer too large").into_response();
    }
    let raw = String::from_utf8_lossy(&body).trim().to_string();
    let json_mode = raw.starts_with('{');
    let js_bytes = if json_mode {
        raw.as_bytes().to_vec()
    } else {
        match decode_b64_flexible(&raw) {
            Ok(b) => b,
            Err(_) => {
                st.webrtc.record_bad_offer();
                return (StatusCode::BAD_REQUEST, "body is not base64").into_response();
            }
        }
    };
    let offer: SdpJson = match serde_json::from_slice::<SdpJson>(&js_bytes) {
        Ok(o) if !o.sdp.is_empty() => o,
        _ => {
            st.webrtc.record_bad_offer();
            return (
                StatusCode::BAD_REQUEST,
                r#"body must be {"type":"offer","sdp":"..."}"#,
            )
                .into_response();
        }
    };
    if !offer.sdp_type.is_empty() && offer.sdp_type != "offer" {
        st.webrtc.record_bad_offer();
        return (StatusCode::BAD_REQUEST, "type must be offer").into_response();
    }
    match st
        .webrtc
        .answer("compat", addr.ip().to_string(), &offer.sdp)
        .await
    {
        Ok((_id, answer_sdp)) => {
            let out = serde_json::to_vec(&SdpJson {
                sdp_type: "answer".into(),
                sdp: answer_sdp,
            })
            .unwrap_or_default();
            if json_mode {
                (
                    StatusCode::OK,
                    [(header::CONTENT_TYPE, "application/json")],
                    out,
                )
                    .into_response()
            } else {
                (
                    StatusCode::OK,
                    [(header::CONTENT_TYPE, "text/plain")],
                    encode_b64(&out),
                )
                    .into_response()
            }
        }
        Err(e) => answer_err_response(e),
    }
}

async fn webrtc_whep_create(
    ConnectInfo(addr): ConnectInfo<SocketAddr>,
    State(st): State<AppState>,
    body: Bytes,
) -> impl IntoResponse {
    if body.len() > MAX_OFFER_BYTES {
        return (StatusCode::BAD_REQUEST, "offer too large").into_response();
    }
    let offer_sdp = String::from_utf8_lossy(&body).to_string();
    match st
        .webrtc
        .answer("whep", addr.ip().to_string(), &offer_sdp)
        .await
    {
        Ok((id, answer_sdp)) => (
            StatusCode::CREATED,
            [
                ("Content-Type".to_string(), "application/sdp".to_string()),
                ("Location".to_string(), format!("/whep/{id}")),
            ],
            answer_sdp,
        )
            .into_response(),
        Err(e) => answer_err_response(e),
    }
}

async fn webrtc_whep_delete(
    State(st): State<AppState>,
    AxumPath(id): AxumPath<u64>,
) -> impl IntoResponse {
    if st.webrtc.close_session(id).await {
        StatusCode::OK
    } else {
        StatusCode::NOT_FOUND
    }
}

#[cfg(test)]
mod tests {
    use axum::body::to_bytes;
    use axum::http::Request;
    use tower::ServiceExt;
    use webrtc::api::media_engine::{MediaEngine, MIME_TYPE_H264};
    use webrtc::api::APIBuilder;
    use webrtc::peer_connection::configuration::RTCConfiguration;
    use webrtc::rtp_transceiver::rtp_codec::{
        RTCRtpCodecCapability, RTCRtpCodecParameters, RTPCodecType,
    };
    use webrtc::rtp_transceiver::rtp_transceiver_direction::RTCRtpTransceiverDirection;
    use webrtc::rtp_transceiver::RTCRtpTransceiverInit;

    use super::*;

    fn test_state() -> AppState {
        let hub = Hub::new();
        hub.publish(
            vec![
                vec![0x67, 0x42, 0x00, 0x1e],
                vec![0x68, 0xce, 0x38, 0x80],
                vec![0x65, 0x88, 0x84],
            ],
            Instant::now(),
        );
        let dir = std::env::temp_dir().join(format!(
            "k2cam_test_{}_{}",
            std::process::id(),
            Utc_nanos()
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
        let webrtc = WebRtcServer::new(
            WebRtcConfig {
                include_loopback: true,
                ..Default::default()
            },
            Arc::clone(&hub),
        )
        .unwrap();
        let moonraker = Some(MoonrakerAgent::new(MoonrakerConfig::default(), Arc::clone(&tl)));
        AppState {
            started: Instant::now(),
            cam: CameraRunner::new("auto".into(), "".into(), 1280, 720, 30, Arc::clone(&hub)),
            snap: Snapshotter::new("", Arc::clone(&hub)),
            screen: Some(Arc::new(ScreenFeed::new("", Arc::clone(&hub)))),
            tl,
            moonraker,
            rtsp: RtspServer::new("", Arc::clone(&hub)),
            webrtc,
            hub,
            streams: Arc::new(AtomicIsize::new(0)),
            frame_cache: Arc::new(FrameCache::new()),
            max_streams: 4,
        }
    }

    fn Utc_nanos() -> i64 {
        chrono::Utc::now().timestamp_nanos_opt().unwrap_or(0)
    }

    async fn make_h264_offer() -> String {
        let mut me = MediaEngine::default();
        me.register_codec(
            RTCRtpCodecParameters {
                capability: RTCRtpCodecCapability {
                    mime_type: MIME_TYPE_H264.into(),
                    clock_rate: 90000,
                    sdp_fmtp_line:
                        "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f"
                            .into(),
                    ..Default::default()
                },
                payload_type: 102,
                ..Default::default()
            },
            RTPCodecType::Video,
        )
        .unwrap();
        let api = APIBuilder::new().with_media_engine(me).build();
        let pc = api
            .new_peer_connection(RTCConfiguration::default())
            .await
            .unwrap();
        pc.add_transceiver_from_kind(
            RTPCodecType::Video,
            Some(RTCRtpTransceiverInit {
                direction: RTCRtpTransceiverDirection::Recvonly,
                send_encodings: vec![],
            }),
        )
        .await
        .unwrap();
        let offer = pc.create_offer(None).await.unwrap();
        let _ = pc.close().await;
        offer.sdp
    }

    fn with_ci(mut req: Request<Body>, ip: &str) -> Request<Body> {
        let addr: SocketAddr = format!("{ip}:54321").parse().unwrap();
        req.extensions_mut().insert(ConnectInfo(addr));
        req
    }

    #[tokio::test]
    async fn status_snapshot_and_timelapse_routes() {
        let state = test_state();
        let app = build_router(state.clone());

        let resp = app
            .clone()
            .oneshot(Request::builder().uri("/status").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::OK);
        let body = to_bytes(resp.into_body(), 16384).await.unwrap();
        let v: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(v["stream"]["frames"], 1);
        assert_eq!(v["impl"], "rust");
        assert!(v["webrtc"]["stats"].is_object());
        assert!(v["moonraker"].is_object());
        assert!(v["screen"]["decoders"].is_array());

        let snap = app
            .clone()
            .oneshot(Request::builder().uri("/snapshot.h264").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(snap.status(), StatusCode::OK);
        let bytes = to_bytes(snap.into_body(), 16384).await.unwrap();
        assert!(bytes.starts_with(&[0, 0, 0, 1]));

        let s1 = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/timelapse/start?name=benchy")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(s1.status(), StatusCode::OK);

        let s2 = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/timelapse/frame")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(s2.status(), StatusCode::OK);

        let tf = app
            .oneshot(
                Request::builder()
                    .uri("/timelapse/frames")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(tf.status(), StatusCode::OK);
        let tf_bytes = to_bytes(tf.into_body(), 16384).await.unwrap();
        let tf_v: Value = serde_json::from_slice(&tf_bytes).unwrap();
        assert_eq!(tf_v["active"], true);
        assert_eq!(tf_v["frames"], 1);
        let _ = std::fs::remove_dir_all(state.tl.dir());
    }

    #[tokio::test]
    async fn webrtc_compat_whep_and_screen_stream_acl() {
        let state = test_state();
        let app = build_router(state.clone());
        let offer_sdp = make_h264_offer().await;

        // 1) /call/webrtc_local with raw JSON
        let json_body = serde_json::to_vec(&SdpJson {
            sdp_type: "offer".into(),
            sdp: offer_sdp.clone(),
        })
        .unwrap();
        let r = app
            .clone()
            .oneshot(with_ci(
                Request::builder()
                    .method("POST")
                    .uri("/call/webrtc_local")
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from(json_body.clone()))
                    .unwrap(),
                "127.0.0.1",
            ))
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);
        let ans_bytes = to_bytes(r.into_body(), 65536).await.unwrap();
        let ans: SdpJson = serde_json::from_slice(&ans_bytes).unwrap();
        assert_eq!(ans.sdp_type, "answer");
        assert!(ans.sdp.contains("H264"));

        // 2) /call/webrtc_local with base64 JSON (Creality Print wire format)
        let b64_body = encode_b64(&json_body);
        let r_b64 = app
            .clone()
            .oneshot(with_ci(
                Request::builder()
                    .method("POST")
                    .uri("/call/webrtc_local")
                    .body(Body::from(b64_body))
                    .unwrap(),
                "127.0.0.1",
            ))
            .await
            .unwrap();
        assert_eq!(r_b64.status(), StatusCode::OK);
        let ans_b64 = to_bytes(r_b64.into_body(), 65536).await.unwrap();
        let decoded = decode_b64_flexible(&String::from_utf8_lossy(&ans_b64)).unwrap();
        let ans2: SdpJson = serde_json::from_slice(&decoded).unwrap();
        assert_eq!(ans2.sdp_type, "answer");
        assert!(ans2.sdp.contains("H264"));

        // 3) POST /whep + DELETE /whep/:id
        let r_whep = app
            .clone()
            .oneshot(with_ci(
                Request::builder()
                    .method("POST")
                    .uri("/whep")
                    .header(header::CONTENT_TYPE, "application/sdp")
                    .body(Body::from(offer_sdp))
                    .unwrap(),
                "127.0.0.1",
            ))
            .await
            .unwrap();
        assert_eq!(r_whep.status(), StatusCode::CREATED);
        let loc = r_whep
            .headers()
            .get(header::LOCATION)
            .unwrap()
            .to_str()
            .unwrap()
            .to_string();
        assert!(loc.starts_with("/whep/"));
        let r_del = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("DELETE")
                    .uri(&loc)
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_del.status(), StatusCode::OK);

        // 4) /screen/stream rejects non-loopback clients
        let r_forbid = app
            .oneshot(with_ci(
                Request::builder()
                    .uri("/screen/stream?w=440&h=330&fps=30&mode=key")
                    .body(Body::empty())
                    .unwrap(),
                "192.168.13.50",
            ))
            .await
            .unwrap();
        assert_eq!(r_forbid.status(), StatusCode::FORBIDDEN);

        state.webrtc.close_all().await;
        let _ = std::fs::remove_dir_all(state.tl.dir());
    }

    #[test]
    fn config_defaults_to_30fps_and_merges_json() {
        let dir = std::env::temp_dir().join(format!("k2cam_cfg_{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let cfg_path = dir.join("k2cam.json");
        std::fs::write(
            &cfg_path,
            r#"{"listen":":8009","width":640,"height":480,"webrtc_max_sessions":4}"#,
        )
        .unwrap();
        let cli = Cli {
            config: cfg_path,
            device: None,
            file: None,
            width: None,
            height: None,
            fps: None,
            http: None,
            rtsp: None,
            ffmpeg: None,
            timelapse_dir: None,
            timelapse_fps: None,
            moonraker: None,
            max_streams: None,
            version: false,
        };
        let eff = load_effective_config(&cli);
        assert_eq!(eff.fps, 30);
        assert_eq!(eff.http, ":8009");
        assert_eq!(eff.width, 640);
        assert_eq!(eff.height, 480);
        assert_eq!(eff.webrtc_max_sessions, 4);
        assert_eq!(eff.timelapse_dir, "/mnt/UDISK/timelapse");
        assert_eq!(eff.moonraker_url, "ws://127.0.0.1:7125/websocket");
        assert!(eff.auto_timelapse);
        assert!(eff.layer_frames);
        assert_eq!(eff.screen_smooth_cpu_cap, 85.0);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
