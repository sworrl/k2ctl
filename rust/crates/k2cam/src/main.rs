mod h264;
mod hub;
mod rtsp;
mod screen;
mod snapshot;
mod timelapse;
mod v4l2;

use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::atomic::{AtomicIsize, Ordering};
use std::sync::Arc;
use std::time::Instant;

use axum::body::Body;
use axum::extract::{ConnectInfo, Path as AxumPath, Query, State};
use axum::http::{header, StatusCode};
use axum::response::IntoResponse;
use axum::routing::{get, post};
use axum::{Json, Router};
use clap::Parser;
use hub::Hub;
use rtsp::RtspServer;
use screen::ScreenFeed;
use serde::Deserialize;
use serde_json::{json, Value};
use snapshot::Snapshotter;
use timelapse::{TimelapseConfig, TimelapseManager};
use tokio::sync::watch;
use v4l2::CameraRunner;

const VERSION: &str = env!("CARGO_PKG_VERSION");

#[derive(Parser)]
#[command(name = "k2cam", about = "OpenK2 H.264 V4L2 camera, RTSP & timelapse daemon")]
struct Cli {
    #[arg(long = "device", default_value = "auto")]
    device: String,
    #[arg(long = "file", default_value = "")]
    file: String,
    #[arg(long = "width", default_value_t = 1280)]
    width: u32,
    #[arg(long = "height", default_value_t = 720)]
    height: u32,
    #[arg(long = "fps", default_value_t = 15)]
    fps: u32,
    #[arg(long = "http", default_value = ":8000")]
    http: String,
    #[arg(long = "rtsp", default_value = ":8554")]
    rtsp: String,
    #[arg(long = "ffmpeg", default_value = "/usr/bin/ffmpeg")]
    ffmpeg: String,
    #[arg(long = "timelapse-dir", default_value = "/mnt/UDISK/printer_data/timelapse")]
    timelapse_dir: String,
    #[arg(long = "timelapse-fps", default_value_t = 30)]
    timelapse_fps: u32,
    #[arg(long = "max-streams", default_value_t = 4)]
    max_streams: isize,
    #[arg(long = "version")]
    version: bool,
}

#[derive(Clone)]
struct AppState {
    started: Instant,
    hub: Arc<Hub>,
    cam: CameraRunner,
    snap: Snapshotter,
    screen: Arc<ScreenFeed>,
    tl: Arc<TimelapseManager>,
    rtsp: Arc<RtspServer>,
    streams: Arc<AtomicIsize>,
    max_streams: isize,
}

fn build_router(state: AppState) -> Router {
    Router::new()
        .route("/", get(index))
        .route("/status", get(status))
        .route("/snapshot.h264", get(snap_h264))
        .route("/snapshot.jpg", get(snap_jpg))
        .route("/stream.h264", get(stream_h264))
        .route("/timelapse", get(tl_status))
        .route("/timelapse/start", post(tl_start))
        .route("/timelapse/frame", post(tl_frame))
        .route("/timelapse/finish", post(tl_finish))
        .route("/timelapse/cancel", post(tl_cancel))
        .route("/timelapse/files/{name}", get(tl_file))
        .route("/timelapse/frame/{n}", get(tl_frame_get))
        .route("/screen/frame", get(screen_frame))
        .route("/call/webrtc_local", post(webrtc_unavailable))
        .route("/whep", post(webrtc_unavailable))
        .with_state(state)
}

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    let cli = Cli::parse();
    if cli.version {
        println!("k2cam {VERSION}");
        return Ok(());
    }
    let filter = tracing_subscriber::EnvFilter::try_from_default_env()
        .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info"));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    let hub = Hub::new();
    let cam = CameraRunner::new(
        cli.device.clone(),
        cli.file.clone(),
        cli.width,
        cli.height,
        cli.fps,
        Arc::clone(&hub),
    );
    let snap = Snapshotter::new(&cli.ffmpeg, Arc::clone(&hub));
    let screen = Arc::new(ScreenFeed::new(&cli.ffmpeg, Arc::clone(&hub)));
    let tl_dir = PathBuf::from(&cli.timelapse_dir);
    let tl = TimelapseManager::new(
        TimelapseConfig {
            dir: tl_dir.clone(),
            work_dir: tl_dir.join(".k2cam"),
            fps: cli.timelapse_fps,
            ffmpeg: cli.ffmpeg.clone(),
            ..Default::default()
        },
        Arc::clone(&hub),
    );
    let rtsp_addr = if cli.rtsp.starts_with(':') {
        format!("0.0.0.0{}", cli.rtsp)
    } else {
        cli.rtsp.clone()
    };
    let rtsp = RtspServer::new(rtsp_addr, Arc::clone(&hub));

    let (sd_tx, sd_rx) = watch::channel(false);

    let cam_bg = cam.clone();
    let sd_cam = sd_rx.clone();
    let cam_task = tokio::spawn(async move {
        cam_bg.run(sd_cam).await;
    });

    let rtsp_bg = Arc::clone(&rtsp);
    let sd_rtsp = sd_rx.clone();
    let rtsp_task = tokio::spawn(async move {
        rtsp_bg.run(sd_rtsp).await;
    });

    let app_state = AppState {
        started: Instant::now(),
        hub,
        cam,
        snap,
        screen,
        tl,
        rtsp,
        streams: Arc::new(AtomicIsize::new(0)),
        max_streams: cli.max_streams,
    };

    let http_addr: SocketAddr = if cli.http.starts_with(':') {
        format!("0.0.0.0{}", cli.http)
    } else {
        cli.http.clone()
    }
    .parse()?;

    let listener = tokio::net::TcpListener::bind(http_addr).await?;
    tracing::info!("k2cam {VERSION} listening on {http_addr}");
    axum::serve(
        listener,
        build_router(app_state).into_make_service_with_connect_info::<SocketAddr>(),
    )
    .with_graceful_shutdown(async move {
        let _ = tokio::signal::ctrl_c().await;
        let _ = sd_tx.send(true);
    })
    .await?;

    let _ = tokio::join!(cam_task, rtsp_task);
    Ok(())
}

async fn index() -> &'static str {
    concat!(
        "k2cam\n",
        "GET  /status\n",
        "GET  /snapshot.h264\n",
        "GET  /snapshot.jpg\n",
        "GET  /stream.h264\n",
        "GET  /timelapse\n",
        "POST /timelapse/{start,frame,finish,cancel}\n",
        "GET  /screen/frame?w=&h=\n",
    )
}

async fn status(State(st): State<AppState>) -> Json<Value> {
    let hs = st.hub.stats();
    let (jpeg_ok, jpeg_note) = st.snap.jpeg_available();
    Json(json!({
        "version": VERSION,
        "uptime_s": st.started.elapsed().as_secs(),
        "camera": st.cam.state(),
        "stream": {
            "frames": hs.frames,
            "bytes": hs.bytes,
            "gen": hs.gen,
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
    }))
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
    match st.tl.start(&q.name) {
        Ok(()) => (StatusCode::OK, Json(json!({"status": st.tl.status()}))).into_response(),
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
        Ok(res) => (
            StatusCode::OK,
            Json(json!({"result": res, "status": st.tl.status()})),
        )
            .into_response(),
        Err(e) => (
            StatusCode::CONFLICT,
            Json(json!({"error": e.to_string(), "status": st.tl.status()})),
        )
            .into_response(),
    }
}

async fn tl_cancel(State(st): State<AppState>) -> impl IntoResponse {
    match st.tl.cancel() {
        Ok(()) => (StatusCode::OK, Json(json!({"status": st.tl.status()}))).into_response(),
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

async fn tl_frame_get(State(st): State<AppState>, AxumPath(n): AxumPath<usize>) -> impl IntoResponse {
    match st.tl.read_frame_h264(n) {
        Some(bytes) => (StatusCode::OK, [(header::CONTENT_TYPE, "video/h264")], bytes).into_response(),
        None => StatusCode::NOT_FOUND.into_response(),
    }
}

#[derive(Deserialize)]
struct ScreenQuery {
    #[serde(default)]
    w: u16,
    #[serde(default)]
    h: u16,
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
    let Ok((w, h, _)) = st.screen.validate(q.w, q.h, &q.mode) else {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({"error": "invalid w/h/mode"})),
        )
            .into_response();
    };
    match st.screen.decode_bgra_frame(w, h).await {
        Ok((pix, seq)) => (
            StatusCode::OK,
            [
                ("Content-Type".to_string(), "application/octet-stream".to_string()),
                ("X-Width".to_string(), w.to_string()),
                ("X-Height".to_string(), h.to_string()),
                ("X-Pixel-Format".to_string(), "BGRA".to_string()),
                ("X-Frame-Seq".to_string(), seq.to_string()),
            ],
            pix,
        )
            .into_response(),
        Err(e) => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": e.to_string()})),
        )
            .into_response(),
    }
}

async fn webrtc_unavailable() -> impl IntoResponse {
    (
        StatusCode::SERVICE_UNAVAILABLE,
        Json(json!({"error": "use /stream.h264, /snapshot.jpg, or rtsp://printer:8554/live"})),
    )
}

#[cfg(test)]
mod tests {
    use axum::body::to_bytes;
    use axum::http::Request;
    use tower::ServiceExt;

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
        let dir = std::env::temp_dir().join(format!("k2cam_test_{}", std::process::id()));
        let tl = TimelapseManager::new(
            TimelapseConfig {
                dir: dir.clone(),
                work_dir: dir.join(".k2cam"),
                ..Default::default()
            },
            Arc::clone(&hub),
        );
        AppState {
            started: Instant::now(),
            cam: CameraRunner::new("auto".into(), "".into(), 1280, 720, 15, Arc::clone(&hub)),
            snap: Snapshotter::new("", Arc::clone(&hub)),
            screen: Arc::new(ScreenFeed::new("", Arc::clone(&hub))),
            tl,
            rtsp: RtspServer::new("", Arc::clone(&hub)),
            hub,
            streams: Arc::new(AtomicIsize::new(0)),
            max_streams: 4,
        }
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
        let _ = std::fs::remove_dir_all(state.tl.dir());
    }
}
