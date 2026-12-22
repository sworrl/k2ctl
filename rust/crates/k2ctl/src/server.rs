use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use axum::body::Body;
use axum::extract::ws::{Message, WebSocket, WebSocketUpgrade};
use axum::extract::{DefaultBodyLimit, Path as AxumPath, Query, State};
use axum::http::{header, HeaderValue, StatusCode, Uri};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post};
use axum::{Json, Router};
use k2_ota::{
    apply_image, check_for_update, detect_active_slot, load_pending, manual_rollback, now_iso,
    perform_ota_update, OtaConfig, OtaError, OtaManifest, OtaPhase, OtaStatus, SystemOps,
};
use k2_proto::moonraker::MoonrakerClient;
use rust_embed::RustEmbed;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::sync::{broadcast, RwLock};
use tower_http::cors::CorsLayer;

use crate::state::{compute_fan_ctrl, recommend_fans, K2CoreSnapshot, Status};
use crate::store::{
    write_json_atomic, BayOverride, BayStore, Catalog, MotionHistoryStore, Profile, ShareStore,
    TempHistoryStore,
};

#[derive(RustEmbed)]
#[folder = "../../../web/dist"]
struct WebAssets;

#[derive(Clone)]
pub struct AppState {
    pub moon: Arc<MoonrakerClient>,
    pub k2cam_base: String,
    pub http: reqwest::Client,
    pub catalog: Arc<Catalog>,
    pub bays: Arc<BayStore>,
    pub jobs: Arc<crate::store::JobStore>,
    pub share: Arc<ShareStore>,
    pub temps: Arc<RwLock<TempHistoryStore>>,
    pub motion: Arc<RwLock<MotionHistoryStore>>,
    pub status: Arc<RwLock<Status>>,
    pub k2core: Arc<RwLock<K2CoreSnapshot>>,
    pub ws_tx: broadcast::Sender<String>,
    pub ota_cfg: Arc<RwLock<OtaConfig>>,
    pub ota_status: Arc<RwLock<OtaStatus>>,
    pub ota_cfg_path: PathBuf,
    pub ota_ops: Arc<dyn SystemOps>,
    pub gcode_root: PathBuf,
}

pub fn build_router(state: AppState) -> Router {
    Router::new()
        .route("/api/version", get(get_version))
        .route("/api/heal", get(get_heal).post(post_heal))
        .route("/api/status", get(get_status))
        .route("/api/ws", get(ws_handler))
        .route("/api/profiles", get(get_profiles).post(upsert_profile))
        .route("/api/profiles/reload", post(post_profiles_reload))
        .route("/api/profiles/:id", axum::routing::delete(delete_profile))
        .route("/api/temps/history", get(get_temps_history))
        .route("/api/files", get(get_files))
        .route("/api/files/gcode", get(get_file_gcode))
        .route("/api/motion", get(get_motion))
        .route("/api/chamber", post(post_chamber))
        .route("/api/cfs/:box/:slot/material", post(post_cfs_material))
        .route("/api/print/:action", post(post_print_action))
        .route("/api/light", post(post_light))
        .route("/api/fans", get(get_fans).post(post_fans))
        .route("/api/fans/recommended", post(post_fans_recommended))
        .route("/api/jobs", get(get_jobs))
        .route("/api/jobs/:id/thumb", get(get_job_thumb))
        .route("/api/costs/settings", get(get_cost_settings).post(post_cost_settings))
        .route(
            "/api/costs/estimate",
            post(post_cost_estimate).layer(DefaultBodyLimit::max(4 * 1024 * 1024)),
        )
        .route("/api/gcode", post(post_gcode))
        .route("/api/share", get(get_share).post(post_share))
        .route("/api/share/link", post(post_share_link).delete(delete_share_link))
        .route("/api/share/test", post(post_share_test))
        .route("/api/camera/offer", post(post_camera_offer))
        .route("/api/camera/snapshot.jpg", get(get_camera_snapshot))
        .route("/api/camera/capture.jpg", get(get_camera_snapshot))
        .route("/api/timelapse/frames", get(get_timelapse_frames))
        .route("/api/timelapse/frame/:n", get(get_timelapse_frame))
        .route("/api/ota/status", get(get_ota_status))
        .route("/api/ota/check", post(post_ota_check))
        .route("/api/ota/apply", post(post_ota_apply))
        .route("/api/ota/rollback", post(post_ota_rollback))
        .route("/api/ota/config", post(post_ota_config))
        .fallback(static_asset)
        .layer(CorsLayer::permissive())
        .with_state(state)
}

fn api_error(status: StatusCode, msg: impl Into<String>) -> (StatusCode, Json<Value>) {
    (status, Json(json!({ "error": msg.into() })))
}

fn find_openk2_bin() -> Option<PathBuf> {
    for p in [
        "/usr/lib/openk2/bin/openk2",
        "/mnt/UDISK/openk2/bin/openk2",
        "/usr/sbin/openk2",
    ] {
        let pb = PathBuf::from(p);
        if pb.exists() {
            return Some(pb);
        }
    }
    None
}

fn load_fw_guard(state_dir: &Path) -> Value {
    let p = state_dir.join("last_fw.json");
    std::fs::read_to_string(&p)
        .ok()
        .and_then(|s| serde_json::from_str::<Value>(&s).ok())
        .unwrap_or(Value::Null)
}

pub async fn run_openk2_heal(recover_klipper: bool) -> Result<Value, String> {
    let Some(bin) = find_openk2_bin() else {
        return Err("openk2 binary not found".into());
    };
    let mut cmd = tokio::process::Command::new(bin);
    cmd.arg("heal");
    if recover_klipper {
        cmd.arg("--recover-klipper");
    }
    let out = cmd.output().await.map_err(|e| e.to_string())?;
    if !out.status.success() {
        return Err(String::from_utf8_lossy(&out.stderr).trim().to_string());
    }
    serde_json::from_slice::<Value>(&out.stdout).map_err(|e| e.to_string())
}

async fn get_version(State(st): State<AppState>) -> Json<Value> {
    let state_dir = st.ota_cfg.read().await.state_dir.clone();
    Json(json!({
        "version": env!("CARGO_PKG_VERSION"),
        "firmware_guard": load_fw_guard(&state_dir),
    }))
}

async fn get_heal(State(st): State<AppState>) -> Json<Value> {
    let state_dir = st.ota_cfg.read().await.state_dir.clone();
    Json(load_fw_guard(&state_dir))
}

async fn post_heal(
    State(st): State<AppState>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    match run_openk2_heal(true).await {
        Ok(val) => Ok(Json(val)),
        Err(err) => {
            let state_dir = st.ota_cfg.read().await.state_dir.clone();
            let cached = load_fw_guard(&state_dir);
            if !cached.is_null() {
                Err(api_error(
                    StatusCode::SERVICE_UNAVAILABLE,
                    format!("{err} (cached state available at GET /api/heal)"),
                ))
            } else {
                Err(api_error(StatusCode::SERVICE_UNAVAILABLE, err))
            }
        }
    }
}

async fn get_status(State(st): State<AppState>) -> Json<Status> {
    Json(st.status.read().await.clone())
}

async fn ws_handler(ws: WebSocketUpgrade, State(st): State<AppState>) -> impl IntoResponse {
    ws.on_upgrade(move |socket| serve_ws(socket, st))
}

async fn serve_ws(mut socket: WebSocket, st: AppState) {
    let initial = {
        let snap = st.status.read().await.clone();
        serde_json::to_string(&snap).ok()
    };
    if let Some(txt) = initial {
        if socket.send(Message::Text(txt)).await.is_err() {
            return;
        }
    }
    let mut rx = st.ws_tx.subscribe();
    loop {
        tokio::select! {
            msg = rx.recv() => {
                match msg {
                    Ok(txt) => {
                        if socket.send(Message::Text(txt)).await.is_err() {
                            break;
                        }
                    }
                    Err(broadcast::error::RecvError::Lagged(_)) => continue,
                    Err(broadcast::error::RecvError::Closed) => break,
                }
            }
            incoming = socket.recv() => {
                match incoming {
                    Some(Ok(Message::Ping(p))) => {
                        if socket.send(Message::Pong(p)).await.is_err() {
                            break;
                        }
                    }
                    Some(Ok(Message::Close(_))) | None | Some(Err(_)) => break,
                    _ => {}
                }
            }
        }
    }
}

async fn get_profiles(State(st): State<AppState>) -> Json<Vec<Profile>> {
    Json(st.catalog.all())
}

async fn upsert_profile(
    State(st): State<AppState>,
    Json(prof): Json<Profile>,
) -> Result<Json<Profile>, (StatusCode, Json<Value>)> {
    st.catalog
        .upsert(prof)
        .map(Json)
        .map_err(|e| api_error(StatusCode::BAD_REQUEST, e.to_string()))
}

async fn post_profiles_reload(
    State(st): State<AppState>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    st.catalog
        .reload()
        .map(|count| Json(json!({ "count": count })))
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))
}

async fn delete_profile(
    State(st): State<AppState>,
    AxumPath(id): AxumPath<String>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    match st.catalog.delete(&id) {
        Ok(true) => Ok(Json(json!({ "ok": true }))),
        Ok(false) => Err(api_error(StatusCode::NOT_FOUND, format!("unknown profile {id}"))),
        Err(e) => Err(api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string())),
    }
}

async fn get_temps_history(State(st): State<AppState>) -> Json<crate::store::TempsHistory> {
    Json(st.temps.read().await.snapshot())
}

#[derive(Debug, Clone, Serialize)]
struct GFileEntry {
    path: String,
    size: u64,
    modified: i64,
}

async fn get_files(State(st): State<AppState>) -> Json<Vec<GFileEntry>> {
    if let Ok(res) = st.moon.http_get_json("/server/files/list?root=gcodes").await {
        if let Some(arr) = res.as_array() {
            let mut out: Vec<GFileEntry> = arr
                .iter()
                .filter_map(|item| {
                    let path = item.get("path")?.as_str()?.to_string();
                    let size = item.get("size").and_then(|v| v.as_u64()).unwrap_or(0);
                    let modified = item
                        .get("modified")
                        .and_then(|v| v.as_f64())
                        .unwrap_or(0.0) as i64;
                    Some(GFileEntry {
                        path,
                        size,
                        modified,
                    })
                })
                .collect();
            out.sort_by(|a, b| b.modified.cmp(&a.modified));
            return Json(out);
        }
    }
    Json(scan_local_gcodes(&st.gcode_root, &st.gcode_root))
}

fn scan_local_gcodes(root: &Path, dir: &Path) -> Vec<GFileEntry> {
    let mut out = Vec::new();
    let Ok(entries) = std::fs::read_dir(dir) else {
        return out;
    };
    for ent in entries.flatten() {
        let path = ent.path();
        if path.is_dir() {
            out.extend(scan_local_gcodes(root, &path));
            continue;
        }
        let lower = path
            .extension()
            .and_then(|e| e.to_str())
            .unwrap_or("")
            .to_ascii_lowercase();
        if !matches!(lower.as_str(), "gcode" | "gco" | "g") {
            continue;
        }
        if let Ok(meta) = ent.metadata() {
            let modified = meta
                .modified()
                .ok()
                .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok())
                .map(|d| d.as_secs() as i64)
                .unwrap_or(0);
            let rel = path
                .strip_prefix(root)
                .unwrap_or(&path)
                .to_string_lossy()
                .replace('\\', "/");
            out.push(GFileEntry {
                path: rel,
                size: meta.len(),
                modified,
            });
        }
    }
    out.sort_by(|a, b| b.modified.cmp(&a.modified));
    out
}

async fn get_motion(State(st): State<AppState>) -> Json<Value> {
    let samples = st.motion.read().await.snapshot();
    Json(json!({
        "now": now_iso(),
        "samples": samples,
    }))
}

#[derive(Deserialize)]
struct ChamberReq {
    fan_threshold: Option<i32>,
    heat: Option<i32>,
}

async fn post_chamber(
    State(st): State<AppState>,
    Json(req): Json<ChamberReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    if req.fan_threshold.is_none() && req.heat.is_none() {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "body must set fan_threshold or heat",
        ));
    }
    let mut sent = Vec::new();
    if let Some(t) = req.fan_threshold {
        if !(0..=100).contains(&t) {
            return Err(api_error(
                StatusCode::BAD_REQUEST,
                "fan_threshold out of 0..100 range",
            ));
        }
        let cmd = format!("M141 S{t}");
        st.moon
            .script(&cmd, Duration::from_secs(10))
            .await
            .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
        sent.push(cmd);
    }
    if let Some(h) = req.heat {
        if !(0..=70).contains(&h) {
            return Err(api_error(
                StatusCode::BAD_REQUEST,
                "chamber heat out of 0..70 range",
            ));
        }
        let cmd = format!("SET_HEATER_TEMPERATURE HEATER=chamber_heater TARGET={h}");
        st.moon
            .script(&cmd, Duration::from_secs(10))
            .await
            .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
        sent.push(cmd);
    }
    Ok(Json(json!({ "ok": true, "sent": sent })))
}

#[derive(Deserialize)]
struct MaterialReq {
    profile: Option<String>,
    vendor: Option<String>,
    name: Option<String>,
    #[serde(rename = "type")]
    material_type: Option<String>,
    color: Option<String>,
    notes: Option<String>,
    force: Option<bool>,
}

async fn post_cfs_material(
    State(st): State<AppState>,
    AxumPath((box_id, slot)): AxumPath<(i32, i32)>,
    Json(req): Json<MaterialReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let prof = req
        .profile
        .as_deref()
        .filter(|s| !s.is_empty())
        .and_then(|id| st.catalog.get(id))
        .or_else(|| match (&req.vendor, &req.name) {
            (Some(v), Some(n)) => st.catalog.find(v, n),
            _ => None,
        });

    if box_id < 4 {
        if let Some(p) = &prof {
            let (ok, reason) = p.cfs_ok();
            if !ok && (p.flexible() || !req.force.unwrap_or(false)) {
                return Err((
                    StatusCode::BAD_REQUEST,
                    Json(json!({
                        "error": reason,
                        "cfs_incompatible": true,
                        "flexible": p.flexible(),
                    })),
                ));
            }
        } else if let Some(mt) = &req.material_type {
            let tmp = Profile {
                id: String::new(),
                vendor: req.vendor.clone().unwrap_or_default(),
                name: req.name.clone().unwrap_or_default(),
                material_type: mt.clone(),
                min_temp: 200,
                max_temp: 220,
                pressure: 0.04,
                rfid: String::new(),
                color: req.color.clone().unwrap_or_default(),
                colors: Vec::new(),
                density: 0.0,
                notes: String::new(),
                slicer_preset: String::new(),
                fans: None,
                cfs: None,
                warnings: Vec::new(),
                dry: None,
            };
            if tmp.flexible() {
                return Err((
                    StatusCode::BAD_REQUEST,
                    Json(json!({
                        "error": tmp.cfs_ok().1,
                        "cfs_incompatible": true,
                        "flexible": true,
                    })),
                ));
            }
        }
    }

    let profile_id = prof
        .as_ref()
        .map(|p| p.id.clone())
        .or(req.profile)
        .unwrap_or_default();
    st.bays
        .set(BayOverride {
            box_id,
            slot,
            profile: profile_id.clone(),
            colors: Vec::new(),
            notes: req.notes.unwrap_or_default(),
        })
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;

    if st.moon.is_connected() {
        let core_box = if box_id == 4 { 0 } else { box_id + 1 };
        let core_slot = match slot {
            0 => "A",
            1 => "B",
            2 => "C",
            3 => "D",
            _ => "",
        };
        let material = prof
            .as_ref()
            .map(|p| p.material_type.clone())
            .or_else(|| req.material_type.clone())
            .unwrap_or_default();
        let color = req
            .color
            .clone()
            .or_else(|| prof.as_ref().map(|p| p.color.clone()))
            .unwrap_or_default();
        if !material.is_empty() || !color.is_empty() {
            let _ = st
                .moon
                .call_extension(
                    "k2core",
                    "k2core_cfs_set",
                    json!({
                        "box": core_box,
                        "slot": core_slot,
                        "material": material,
                        "color": color,
                    }),
                    Duration::from_secs(5),
                )
                .await;
        }
    }

    Ok(Json(json!({ "ok": true })))
}

#[derive(Deserialize, Default)]
struct ConfirmReq {
    #[serde(default)]
    confirm: bool,
}

async fn post_print_action(
    State(st): State<AppState>,
    AxumPath(action): AxumPath<String>,
    body: Option<Json<ConfirmReq>>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let endpoint = match action.as_str() {
        "pause" => "/printer/print/pause",
        "resume" => "/printer/print/resume",
        "cancel" => {
            if !body.map(|b| b.confirm).unwrap_or(false) {
                return Err(api_error(
                    StatusCode::BAD_REQUEST,
                    "cancel requires confirm: true",
                ));
            }
            "/printer/print/cancel"
        }
        _ => return Err(api_error(StatusCode::NOT_FOUND, format!("unknown action {action}"))),
    };
    st.moon
        .http_post_json(endpoint, json!({}))
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    Ok(Json(json!({ "ok": true })))
}

#[derive(Deserialize)]
struct LightReq {
    on: Option<bool>,
    level: Option<f64>,
    ramp_ms: Option<u64>,
}

async fn post_light(
    State(st): State<AppState>,
    Json(req): Json<LightReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    if req.on.is_none() && req.level.is_none() {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "body must include on or level",
        ));
    }
    let target = if let Some(l) = req.level {
        let clamped = l.clamp(0.0, 1.0);
        if req.on == Some(false) {
            0.0
        } else {
            clamped
        }
    } else if req.on == Some(true) {
        1.0
    } else {
        0.0
    };
    let is_on = target > 0.0;

    let mut args = serde_json::Map::new();
    if let Some(on) = req.on {
        args.insert("on".into(), json!(on));
    }
    if let Some(level) = req.level {
        args.insert("level".into(), json!(level.clamp(0.0, 1.0)));
    }
    if let Some(ramp_ms) = req.ramp_ms {
        args.insert("ramp_ms".into(), json!(ramp_ms.min(10_000)));
    }

    let err_msg = match st
        .moon
        .call_extension(
            "k2core",
            "k2core_light",
            Value::Object(args),
            Duration::from_secs(5),
        )
        .await
    {
        Ok(res) => {
            let ramp_ms = res
                .get("ramp_ms")
                .and_then(|v| v.as_u64())
                .or(req.ramp_ms)
                .unwrap_or(800);
            let mut g = st.status.write().await;
            g.light = is_on;
            g.stage.light = is_on;
            return Ok(Json(json!({
                "ok": true,
                "on": is_on,
                "level": target,
                "ramp_ms": ramp_ms,
                "via": "k2core",
            })));
        }
        Err(e) => e.to_string(),
    };
    if st
        .moon
        .script(
            &format!("SET_PIN PIN=LED VALUE={target:.3}"),
            Duration::from_secs(5),
        )
        .await
        .is_ok()
    {
        let mut g = st.status.write().await;
        g.light = is_on;
        g.stage.light = is_on;
        return Ok(Json(json!({
            "ok": true,
            "on": is_on,
            "level": target,
            "ramp_ms": 0,
            "via": "moonraker",
        })));
    }
    Err(api_error(
        StatusCode::BAD_GATEWAY,
        err_msg,
    ))
}

fn fan_store_and_index(api: &str) -> Option<(&'static str, i32)> {
    match api {
        "part" => Some(("part", 0)),
        "chamber" => Some(("case", 1)),
        "aux" => Some(("aux", 2)),
        _ => None,
    }
}

async fn apply_fan(st: &AppState, api: &str, pct: i32) -> Result<(), String> {
    let (store_key, idx) = fan_store_and_index(api).ok_or_else(|| format!("unknown fan {api}"))?;
    if !(0..=100).contains(&pct) {
        return Err(format!("{api}: percent must be 0..100"));
    }
    let gcode = if pct == 0 {
        format!("M107 P{idx}")
    } else {
        format!("M106 P{idx} S{}", (pct * 255 + 50) / 100)
    };
    st.moon
        .script(&gcode, Duration::from_secs(8))
        .await
        .map_err(|e| e.to_string())?;
    let mut g = st.status.write().await;
    g.fans.insert(store_key.into(), pct);
    g.fan_on.insert(store_key.into(), pct > 0);
    g.fan_ctrl = compute_fan_ctrl(&g, &st.catalog, &st.bays, None);
    Ok(())
}

async fn get_fans(State(st): State<AppState>) -> Json<crate::state::FanCtrl> {
    let g = st.status.read().await;
    Json(compute_fan_ctrl(&g, &st.catalog, &st.bays, None))
}

#[derive(Deserialize)]
struct FansReq {
    part: Option<i32>,
    aux: Option<i32>,
    chamber: Option<i32>,
    part_on: Option<bool>,
    aux_on: Option<bool>,
    chamber_on: Option<bool>,
}

async fn post_fans(
    State(st): State<AppState>,
    Json(req): Json<FansReq>,
) -> Result<Json<crate::state::FanCtrl>, (StatusCode, Json<Value>)> {
    let snap = st.status.read().await.clone();
    let mut changes: Vec<(&'static str, i32)> = Vec::new();
    let mut push_want = |api: &'static str, pct: Option<i32>, on: Option<bool>| {
        if let Some(p) = pct {
            changes.push((api, p));
        } else if let Some(enable) = on {
            let store_key = fan_store_and_index(api).map(|(k, _)| k).unwrap_or("");
            if enable {
                let p = *snap.fans.get(store_key).unwrap_or(&0);
                changes.push((api, if p <= 0 { 100 } else { p }));
            } else {
                changes.push((api, 0));
            }
        }
    };
    push_want("part", req.part, req.part_on);
    push_want("aux", req.aux, req.aux_on);
    push_want("chamber", req.chamber, req.chamber_on);
    if changes.is_empty() {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "body must set part/aux/chamber or part_on/aux_on/chamber_on",
        ));
    }
    for (k, pct) in changes {
        apply_fan(&st, k, pct)
            .await
            .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e))?;
    }
    let g = st.status.read().await;
    Ok(Json(compute_fan_ctrl(&g, &st.catalog, &st.bays, None)))
}

#[derive(Deserialize, Default)]
struct FanRecReq {
    #[serde(default)]
    profile: String,
}

async fn post_fans_recommended(
    State(st): State<AppState>,
    body: Option<Json<FanRecReq>>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let profile_id = body.map(|b| b.profile.clone()).unwrap_or_default();
    let rec = {
        let g = st.status.read().await;
        if !profile_id.is_empty() && st.catalog.get(&profile_id).is_none() {
            return Err(api_error(
                StatusCode::NOT_FOUND,
                format!("unknown profile {profile_id}"),
            ));
        }
        recommend_fans(&g, &st.catalog, &st.bays, Some(&profile_id))
    };
    for (k, pct) in [
        ("part", rec.part),
        ("aux", rec.aux),
        ("chamber", rec.chamber),
    ] {
        apply_fan(&st, k, pct)
            .await
            .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e))?;
    }
    let g = st.status.read().await;
    let ctrl = compute_fan_ctrl(&g, &st.catalog, &st.bays, Some(&profile_id));
    Ok(Json(json!({ "ok": true, "applied": rec, "fans": ctrl })))
}

async fn get_jobs(State(st): State<AppState>) -> Json<crate::store::JobLedger> {
    Json(st.jobs.snapshot())
}

async fn get_job_thumb(
    State(st): State<AppState>,
    AxumPath(id): AxumPath<String>,
) -> Response<Body> {
    let Some(path) = st.jobs.thumb_path(&id) else {
        return Response::builder()
            .status(StatusCode::NOT_FOUND)
            .body(Body::from("not found"))
            .unwrap();
    };
    let Ok(bytes) = tokio::fs::read(&path).await else {
        return Response::builder()
            .status(StatusCode::NOT_FOUND)
            .body(Body::from("not found"))
            .unwrap();
    };
    let ctype = if path.extension().and_then(|e| e.to_str()) == Some("jpg") {
        "image/jpeg"
    } else {
        "image/png"
    };
    Response::builder()
        .status(StatusCode::OK)
        .header(header::CONTENT_TYPE, ctype)
        .header(header::CACHE_CONTROL, "public, max-age=86400")
        .body(Body::from(bytes))
        .unwrap()
}

async fn get_cost_settings(State(st): State<AppState>) -> Json<crate::store::CostSettings> {
    Json(st.jobs.snapshot().settings)
}

#[derive(Deserialize)]
struct CostEstimateReq {
    #[serde(default)]
    name: String,
    #[serde(default)]
    head: String,
    #[serde(default)]
    tail: String,
}

async fn post_cost_estimate(
    State(st): State<AppState>,
    Json(req): Json<CostEstimateReq>,
) -> Json<Value> {
    let tail = if req.tail.is_empty() {
        req.head.as_str()
    } else {
        req.tail.as_str()
    };
    Json(st.jobs.estimate(&req.name, &req.head, tail))
}

#[derive(Deserialize)]
struct GcodePathQuery {
    path: String,
}

fn safe_rel_gcode_path(raw: &str) -> Option<String> {
    let trimmed = raw.trim().replace('\\', "/");
    if trimmed.is_empty() || trimmed.starts_with('/') {
        return None;
    }
    let parts: Vec<&str> = trimmed.split('/').collect();
    if parts.iter().any(|p| *p == ".." || p.is_empty()) {
        return None;
    }
    Some(parts.join("/"))
}

fn encode_url_path(rel: &str) -> String {
    let mut out = String::with_capacity(rel.len());
    for b in rel.bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' | b'/' => {
                out.push(b as char);
            }
            _ => out.push_str(&format!("%{b:02X}")),
        }
    }
    out
}

async fn get_file_gcode(
    State(st): State<AppState>,
    Query(q): Query<GcodePathQuery>,
    headers: axum::http::HeaderMap,
) -> Result<Response<Body>, (StatusCode, Json<Value>)> {
    let Some(rel) = safe_rel_gcode_path(&q.path) else {
        return Err(api_error(StatusCode::BAD_REQUEST, "invalid gcode path"));
    };
    let url = format!(
        "{}/server/files/gcodes/{}",
        st.moon.http_base(),
        encode_url_path(&rel)
    );
    let mut req = st.http.get(&url);
    if let Some(range) = headers.get(header::RANGE).and_then(|v| v.to_str().ok()) {
        req = req.header(reqwest::header::RANGE, range);
    }
    if let Ok(resp) = req.send().await {
        let status =
            StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::BAD_GATEWAY);
        if status.is_success() || status == StatusCode::PARTIAL_CONTENT {
            let mut builder = Response::builder()
                .status(status)
                .header(header::CONTENT_TYPE, "text/plain; charset=utf-8")
                .header(header::CACHE_CONTROL, "private, max-age=3600");
            for h in [
                header::CONTENT_LENGTH,
                header::CONTENT_RANGE,
                header::ACCEPT_RANGES,
                header::LAST_MODIFIED,
                header::ETAG,
            ] {
                if let Some(val) = resp.headers().get(h.as_str()) {
                    if let Ok(hv) = HeaderValue::from_bytes(val.as_bytes()) {
                        builder = builder.header(h, hv);
                    }
                }
            }
            let bytes = resp
                .bytes()
                .await
                .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
            return Ok(builder.body(Body::from(bytes)).unwrap());
        }
    }
    let local = st.gcode_root.join(&rel);
    if local.is_file() {
        let bytes = tokio::fs::read(&local)
            .await
            .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
        return Ok(Response::builder()
            .status(StatusCode::OK)
            .header(header::CONTENT_TYPE, "text/plain; charset=utf-8")
            .header(header::CACHE_CONTROL, "private, max-age=3600")
            .body(Body::from(bytes))
            .unwrap());
    }
    Err(api_error(StatusCode::NOT_FOUND, "gcode file not found"))
}

async fn get_timelapse_frames(
    State(st): State<AppState>,
) -> Result<Response<Body>, (StatusCode, Json<Value>)> {
    let url = format!("{}/timelapse/frames", st.k2cam_base.trim_end_matches('/'));
    let resp = st
        .http
        .get(&url)
        .send()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    let status = StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::BAD_GATEWAY);
    let ctype = resp
        .headers()
        .get(reqwest::header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("application/json")
        .to_string();
    let bytes = resp
        .bytes()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    Ok(Response::builder()
        .status(status)
        .header(header::CONTENT_TYPE, ctype)
        .header(header::CACHE_CONTROL, "no-store")
        .body(Body::from(bytes))
        .unwrap())
}

async fn get_timelapse_frame(
    State(st): State<AppState>,
    AxumPath(n): AxumPath<String>,
) -> Result<Response<Body>, (StatusCode, Json<Value>)> {
    if n.is_empty() || n.contains('/') || n.contains('\\') || n.contains("..") {
        return Err(api_error(StatusCode::BAD_REQUEST, "invalid frame id"));
    }
    let url = format!("{}/timelapse/frame/{n}", st.k2cam_base.trim_end_matches('/'));
    let resp = st
        .http
        .get(&url)
        .send()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    let status = StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::BAD_GATEWAY);
    let ctype = resp
        .headers()
        .get(reqwest::header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("image/jpeg")
        .to_string();
    let bytes = resp
        .bytes()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    Ok(Response::builder()
        .status(status)
        .header(header::CONTENT_TYPE, ctype)
        .header(header::CACHE_CONTROL, "public, max-age=3600")
        .body(Body::from(bytes))
        .unwrap())
}

async fn post_cost_settings(
    State(st): State<AppState>,
    Json(patch): Json<Value>,
) -> Result<Json<crate::store::CostSettings>, (StatusCode, Json<Value>)> {
    st.jobs
        .update_settings(patch)
        .map(Json)
        .map_err(|e| api_error(StatusCode::BAD_REQUEST, e.to_string()))
}

#[derive(Deserialize)]
struct GcodeReq {
    script: String,
}

async fn post_gcode(
    State(st): State<AppState>,
    Json(req): Json<GcodeReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let trimmed = req.script.trim();
    if trimmed.is_empty() {
        return Err(api_error(StatusCode::BAD_REQUEST, "script is required"));
    }
    for line in trimmed.lines() {
        let upper = line.trim().to_ascii_uppercase();
        if upper == "RESTART" || upper == "FIRMWARE_RESTART" {
            return Err(api_error(
                StatusCode::BAD_REQUEST,
                "RESTART and FIRMWARE_RESTART are blocked",
            ));
        }
    }
    st.moon
        .script(trimmed, Duration::from_secs(30))
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    Ok(Json(json!({ "ok": true })))
}

async fn get_share(State(st): State<AppState>) -> Json<crate::store::ShareState> {
    Json(st.share.snapshot())
}

async fn post_share(
    State(st): State<AppState>,
    Json(patch): Json<Value>,
) -> Result<Json<crate::store::ShareState>, (StatusCode, Json<Value>)> {
    st.share
        .patch(&patch)
        .map(Json)
        .map_err(|e| api_error(StatusCode::BAD_REQUEST, e.to_string()))
}

#[derive(Deserialize)]
struct ShareLinkReq {
    link: String,
}

async fn post_share_link(
    State(st): State<AppState>,
    Json(req): Json<ShareLinkReq>,
) -> Result<Json<crate::store::ShareState>, (StatusCode, Json<Value>)> {
    st.share
        .link(&req.link)
        .map(Json)
        .map_err(|e| api_error(StatusCode::BAD_REQUEST, e.to_string()))
}

async fn delete_share_link(
    State(st): State<AppState>,
) -> Result<Json<crate::store::ShareState>, (StatusCode, Json<Value>)> {
    st.share
        .unlink()
        .map(Json)
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))
}

async fn post_share_test(
    State(st): State<AppState>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let share = st
        .share
        .record_test()
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
    let ok = share.last_error.is_empty();
    Ok(Json(json!({ "ok": ok, "share": share })))
}

async fn post_camera_offer(
    State(st): State<AppState>,
    body: String,
) -> Result<Response<Body>, (StatusCode, Json<Value>)> {
    use base64::engine::general_purpose::STANDARD as B64;
    use base64::Engine as _;

    let parsed: Value = serde_json::from_str(&body)
        .map_err(|_| api_error(StatusCode::BAD_REQUEST, "body must be a JSON offer with sdp"))?;
    let sdp = parsed
        .get("sdp")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    if sdp.trim().is_empty() {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "body must be a JSON offer with sdp",
        ));
    }
    let offer_type = parsed
        .get("type")
        .and_then(|v| v.as_str())
        .filter(|s| !s.is_empty())
        .unwrap_or("offer");
    let encoded_offer = B64.encode(serde_json::to_vec(&json!({ "type": offer_type, "sdp": sdp }))
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?);

    let url = format!("{}/call/webrtc_local", st.k2cam_base.trim_end_matches('/'));
    let resp = st
        .http
        .post(&url)
        .timeout(Duration::from_secs(8))
        .header(reqwest::header::CONTENT_TYPE, "text/plain")
        .body(encoded_offer)
        .send()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, format!("camera signaling: {e}")))?;
    let status = resp.status();
    let reply_bytes = resp
        .bytes()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, format!("camera signaling: {e}")))?;
    let reply_str = std::str::from_utf8(&reply_bytes).unwrap_or("").trim();
    if !status.is_success() {
        let preview: String = reply_str.chars().take(120).collect();
        return Err(api_error(
            StatusCode::BAD_GATEWAY,
            format!("camera signaling HTTP {}: {}", status.as_u16(), preview),
        ));
    }
    let decoded = B64
        .decode(reply_str)
        .map_err(|_| {
            let preview: String = reply_str.chars().take(120).collect();
            api_error(
                StatusCode::BAD_GATEWAY,
                format!("camera signaling: unexpected reply {preview:?}"),
            )
        })?;
    let answer: Value = serde_json::from_slice(&decoded).map_err(|_| {
        api_error(
            StatusCode::BAD_GATEWAY,
            "camera signaling: invalid JSON answer",
        )
    })?;
    if answer.get("sdp").and_then(|v| v.as_str()).unwrap_or("").is_empty() {
        return Err(api_error(
            StatusCode::BAD_GATEWAY,
            "camera signaling: no answer in reply",
        ));
    }
    let answer_bytes = serde_json::to_vec(&answer)
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
    Ok(Response::builder()
        .status(StatusCode::OK)
        .header(header::CONTENT_TYPE, "application/json")
        .body(Body::from(answer_bytes))
        .unwrap())
}

async fn get_camera_snapshot(
    State(st): State<AppState>,
) -> Result<Response<Body>, (StatusCode, Json<Value>)> {
    let url = format!("{}/snapshot.jpg", st.k2cam_base.trim_end_matches('/'));
    let resp = st
        .http
        .get(&url)
        .send()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    let status = StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::BAD_GATEWAY);
    let bytes = resp
        .bytes()
        .await
        .map_err(|e| api_error(StatusCode::BAD_GATEWAY, e.to_string()))?;
    Ok(Response::builder()
        .status(status)
        .header(header::CONTENT_TYPE, "image/jpeg")
        .header(header::CACHE_CONTROL, "no-store")
        .body(Body::from(bytes))
        .unwrap())
}

async fn refresh_ota_meta(st: &AppState) {
    let cfg = st.ota_cfg.read().await.clone();
    let slot = detect_active_slot(st.ota_ops.as_ref()).await.ok();
    let pending = load_pending(&cfg.state_dir).await.ok().flatten();
    let mut g = st.ota_status.write().await;
    g.active_slot = slot;
    g.pending_verification = pending;
}

async fn get_ota_status(State(st): State<AppState>) -> Json<Value> {
    refresh_ota_meta(&st).await;
    let status = st.ota_status.read().await.clone();
    let config = st.ota_cfg.read().await.clone();
    let fw_guard = load_fw_guard(&config.state_dir);
    Json(json!({
        "status": status,
        "firmware_guard": fw_guard,
        "config": {
            "enabled": config.enabled,
            "check_interval_hours": config.check_interval_hours,
            "manifest_url": config.manifest_url,
            "auto_apply": config.auto_apply,
            "channel": config.channel,
        }
    }))
}

pub async fn run_ota_check(st: &AppState) -> Result<Option<OtaManifest>, String> {
    let cfg = st.ota_cfg.read().await.clone();
    let cur_ver = {
        let mut g = st.ota_status.write().await;
        g.phase = OtaPhase::Checking;
        g.last_error = None;
        g.current_version.clone()
    };
    let res = check_for_update(&st.http, &cfg, &cur_ver).await;
    refresh_ota_meta(st).await;
    let mut g = st.ota_status.write().await;
    g.last_check = Some(now_iso());
    match res {
        Ok(Some(m)) => {
            g.phase = OtaPhase::Available;
            g.available = Some(m.clone());
            Ok(Some(m))
        }
        Ok(None) => {
            g.phase = OtaPhase::Idle;
            g.available = None;
            Ok(None)
        }
        Err(e) => {
            g.phase = OtaPhase::Error;
            g.last_error = Some(e.to_string());
            Err(e.to_string())
        }
    }
}

async fn post_ota_check(
    State(st): State<AppState>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    match run_ota_check(&st).await {
        Ok(available) => {
            let status = st.ota_status.read().await.clone();
            Ok(Json(json!({ "available": available, "status": status })))
        }
        Err(err) => Err(api_error(StatusCode::BAD_GATEWAY, err)),
    }
}

#[derive(Deserialize, Default)]
struct OtaApplyReq {
    #[serde(default)]
    confirm: bool,
    path: Option<String>,
    #[serde(default = "default_true")]
    reboot: bool,
}

fn default_true() -> bool {
    true
}

fn ota_err_to_http(err: OtaError) -> (StatusCode, Json<Value>) {
    match err {
        OtaError::UnsafeState(msg) => api_error(StatusCode::CONFLICT, msg),
        other => api_error(StatusCode::BAD_GATEWAY, other.to_string()),
    }
}

async fn post_ota_apply(
    State(st): State<AppState>,
    Json(req): Json<OtaApplyReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    if !req.confirm {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "OTA apply requires confirm: true",
        ));
    }
    let cfg = st.ota_cfg.read().await.clone();
    let (cur_ver, avail) = {
        let g = st.ota_status.read().await;
        (g.current_version.clone(), g.available.clone())
    };
    {
        let mut g = st.ota_status.write().await;
        g.phase = if req.path.is_some() {
            OtaPhase::Applying
        } else {
            OtaPhase::Downloading
        };
        g.last_error = None;
    }

    let result = if let Some(local_path) = req.path {
        let p = PathBuf::from(local_path);
        apply_image(
            st.ota_ops.as_ref(),
            &p,
            &cur_ver,
            "local",
            &cfg.state_dir,
            req.reboot,
        )
        .await
    } else if let Some(manifest) = avail {
        {
            let mut g = st.ota_status.write().await;
            g.phase = OtaPhase::Applying;
        }
        perform_ota_update(
            &st.http,
            st.ota_ops.as_ref(),
            &cfg,
            &cur_ver,
            &manifest,
            req.reboot,
        )
        .await
    } else {
        let mut g = st.ota_status.write().await;
        g.phase = OtaPhase::Idle;
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "no available OTA update found; check for updates or pass a local .img path",
        ));
    };

    match result {
        Ok(report) => {
            {
                let mut g = st.ota_status.write().await;
                g.phase = if report.rebooted {
                    OtaPhase::PendingReboot
                } else {
                    OtaPhase::Idle
                };
            }
            refresh_ota_meta(&st).await;
            Ok(Json(json!({ "ok": true, "report": report })))
        }
        Err(err) => {
            {
                let mut g = st.ota_status.write().await;
                g.phase = OtaPhase::Error;
                g.last_error = Some(err.to_string());
            }
            Err(ota_err_to_http(err))
        }
    }
}

#[derive(Deserialize, Default)]
struct OtaRollbackReq {
    #[serde(default)]
    confirm: bool,
}

async fn post_ota_rollback(
    State(st): State<AppState>,
    Json(req): Json<OtaRollbackReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    if !req.confirm {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "OTA rollback requires confirm: true",
        ));
    }
    let state_dir = st.ota_cfg.read().await.state_dir.clone();
    let target = manual_rollback(st.ota_ops.as_ref(), &state_dir)
        .await
        .map_err(ota_err_to_http)?;
    refresh_ota_meta(&st).await;
    Ok(Json(json!({ "ok": true, "slot": target })))
}

async fn post_ota_config(
    State(st): State<AppState>,
    Json(patch): Json<Value>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let updated = {
        let mut g = st.ota_cfg.write().await;
        if let Some(v) = patch.get("enabled").and_then(|v| v.as_bool()) {
            g.enabled = v;
        }
        if let Some(v) = patch.get("check_interval_hours").and_then(|v| v.as_u64()) {
            g.check_interval_hours = v.max(1);
        }
        if let Some(v) = patch.get("manifest_url").and_then(|v| v.as_str()) {
            let trimmed = v.trim();
            if !trimmed.is_empty() {
                g.manifest_url = trimmed.to_string();
            }
        }
        if let Some(v) = patch.get("auto_apply").and_then(|v| v.as_bool()) {
            g.auto_apply = v;
        }
        if let Some(v) = patch.get("channel").and_then(|v| v.as_str()) {
            let trimmed = v.trim();
            if !trimmed.is_empty() {
                g.channel = trimmed.to_string();
            }
        }
        write_json_atomic(&st.ota_cfg_path, &*g)
            .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
        g.clone()
    };
    Ok(Json(json!({
        "enabled": updated.enabled,
        "check_interval_hours": updated.check_interval_hours,
        "manifest_url": updated.manifest_url,
        "auto_apply": updated.auto_apply,
        "channel": updated.channel,
    })))
}

async fn static_asset(uri: Uri) -> Response<Body> {
    let raw = uri.path().trim_start_matches('/');
    let rel = if raw.is_empty() { "index.html" } else { raw };
    if let Some(file) = WebAssets::get(rel) {
        return asset_response(rel, file.data.into_owned());
    }
    if !rel.starts_with("api/") {
        if let Some(index) = WebAssets::get("index.html") {
            return asset_response("index.html", index.data.into_owned());
        }
    }
    Response::builder()
        .status(StatusCode::NOT_FOUND)
        .body(Body::from("not found"))
        .unwrap()
}

fn asset_response(path: &str, bytes: Vec<u8>) -> Response<Body> {
    let mime = mime_guess::from_path(path).first_or_octet_stream();
    let cache = if path == "index.html" {
        "no-store"
    } else {
        "public, max-age=31536000, immutable"
    };
    Response::builder()
        .status(StatusCode::OK)
        .header(
            header::CONTENT_TYPE,
            HeaderValue::from_str(mime.as_ref())
                .unwrap_or(HeaderValue::from_static("application/octet-stream")),
        )
        .header(header::CACHE_CONTROL, cache)
        .body(Body::from(bytes))
        .unwrap()
}

pub fn initial_history() -> (TempHistoryStore, MotionHistoryStore) {
    (TempHistoryStore::new(5, 720), MotionHistoryStore::new(120))
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::http::Request;
    use k2_ota::swupdate::BoxFuture;
    use k2_ota::OtaSafetySnapshot;
    use k2_proto::moonraker::MoonrakerOptions;
    use tower::ServiceExt;

    struct FakeOtaOps {
        safe: bool,
    }

    impl SystemOps for FakeOtaOps {
        fn fw_printenv<'a>(&'a self, key: &'a str) -> BoxFuture<'a, k2_ota::Result<String>> {
            Box::pin(async move {
                match key {
                    "boot_partition" => Ok("bootA".into()),
                    "root_partition" => Ok("rootfsA".into()),
                    _ => Err(OtaError::CommandFailed("missing".into())),
                }
            })
        }
        fn fw_setenv<'a>(&'a self, _k: &'a str, _v: &'a str) -> BoxFuture<'a, k2_ota::Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn swupdate_check<'a>(
            &'a self,
            _img: &'a Path,
            _sel: &'a str,
        ) -> BoxFuture<'a, k2_ota::Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn swupdate_apply<'a>(
            &'a self,
            _img: &'a Path,
            _sel: &'a str,
        ) -> BoxFuture<'a, k2_ota::Result<()>> {
            Box::pin(async { Ok(()) })
        }
        fn safety_snapshot(&self) -> BoxFuture<'_, k2_ota::Result<OtaSafetySnapshot>> {
            let safe = self.safe;
            Box::pin(async move {
                Ok(OtaSafetySnapshot {
                    printer_state: if safe { "ready".into() } else { "printing".into() },
                    extruder_target: 0.0,
                    bed_target: 0.0,
                    chamber_target: 0.0,
                })
            })
        }
        fn reboot(&self) -> BoxFuture<'_, k2_ota::Result<()>> {
            Box::pin(async { Ok(()) })
        }
    }

    fn test_state(safe_ota: bool) -> (AppState, PathBuf) {
        let dir = std::env::temp_dir().join(format!(
            "k2ctl-server-test-{}-{}",
            std::process::id(),
            safe_ota
        ));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();

        let moon = MoonrakerClient::new(MoonrakerOptions {
            ws_url: "ws://127.0.0.1:7125/websocket".into(),
            ..Default::default()
        });
        let (th, mh) = initial_history();
        let (ws_tx, _) = broadcast::channel(16);
        let ota_cfg = OtaConfig {
            ota_dir: dir.join("ota"),
            state_dir: dir.join("state"),
            ..Default::default()
        };
        let state = AppState {
            moon,
            k2cam_base: "http://127.0.0.1:8086".into(),
            http: reqwest::Client::new(),
            catalog: Catalog::load(dir.join("profiles.json")).unwrap(),
            bays: BayStore::load(dir.join("bays.json")).unwrap(),
            jobs: crate::store::JobStore::load(dir.join("jobs.json")).unwrap(),
            share: ShareStore::load(dir.join("share.json")).unwrap(),
            temps: Arc::new(RwLock::new(th)),
            motion: Arc::new(RwLock::new(mh)),
            status: Arc::new(RwLock::new(Status::default())),
            k2core: Arc::new(RwLock::new(K2CoreSnapshot::default())),
            ws_tx,
            ota_cfg: Arc::new(RwLock::new(ota_cfg)),
            ota_status: Arc::new(RwLock::new(OtaStatus::new("0.2.0"))),
            ota_cfg_path: dir.join("ota.json"),
            ota_ops: Arc::new(FakeOtaOps { safe: safe_ota }),
            gcode_root: dir.join("gcodes"),
        };
        (state, dir)
    }

    #[tokio::test]
    async fn status_and_ota_endpoints_work() {
        let (st, dir) = test_state(true);
        let app = build_router(st);

        let r = app
            .clone()
            .oneshot(Request::get("/api/status").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);

        let r_ota = app
            .clone()
            .oneshot(Request::get("/api/ota/status").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(r_ota.status(), StatusCode::OK);
        let body = axum::body::to_bytes(r_ota.into_body(), 1024 * 64)
            .await
            .unwrap();
        let val: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(val["status"]["active_slot"], "a");
        assert_eq!(val["status"]["current_version"], "0.2.0");

        let r_cfg = app
            .clone()
            .oneshot(
                Request::post("/api/ota/config")
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from(r#"{"auto_apply":true,"channel":"beta"}"#))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_cfg.status(), StatusCode::OK);
        let cfg_body = axum::body::to_bytes(r_cfg.into_body(), 1024 * 64)
            .await
            .unwrap();
        let cfg_val: Value = serde_json::from_slice(&cfg_body).unwrap();
        assert_eq!(cfg_val["auto_apply"], true);
        assert_eq!(cfg_val["channel"], "beta");

        let r_unconfirmed = app
            .clone()
            .oneshot(
                Request::post("/api/ota/apply")
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from(r#"{"confirm":false}"#))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_unconfirmed.status(), StatusCode::BAD_REQUEST);

        let r_index = app
            .oneshot(Request::get("/").body(Body::empty()).unwrap())
            .await
            .unwrap();
        assert_eq!(r_index.status(), StatusCode::OK);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn ota_apply_rejects_while_printing() {
        let (st, dir) = test_state(false);
        let img = dir.join("test.img");
        std::fs::write(&img, b"dummy").unwrap();
        let app = build_router(st);

        let payload = json!({
            "confirm": true,
            "path": img.to_string_lossy(),
            "reboot": false
        });
        let resp = app
            .oneshot(
                Request::post("/api/ota/apply")
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from(payload.to_string()))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::CONFLICT);

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn camera_offer_rejects_bad_or_empty_sdp() {
        let (st, dir) = test_state(true);
        let app = build_router(st);

        for body in ["not json", r#"{"type":"offer","sdp":""}"#, r#"{"type":"offer"}"#] {
            let resp = app
                .clone()
                .oneshot(
                    Request::post("/api/camera/offer")
                        .header(header::CONTENT_TYPE, "application/json")
                        .body(Body::from(body))
                        .unwrap(),
                )
                .await
                .unwrap();
            assert_eq!(resp.status(), StatusCode::BAD_REQUEST, "body={body}");
        }

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn costs_profiles_gcode_and_light_req() {
        let dir = std::env::temp_dir().join(format!(
            "k2ctl-server-test-costs-{}",
            std::process::id()
        ));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let moon = MoonrakerClient::new(MoonrakerOptions {
            ws_url: "ws://127.0.0.1:7125/websocket".into(),
            http_url: "http://127.0.0.1:1".into(),
            ..Default::default()
        });
        let (th, mh) = initial_history();
        let (ws_tx, _) = broadcast::channel(16);
        let st = AppState {
            moon,
            k2cam_base: "http://127.0.0.1:1".into(),
            http: reqwest::Client::new(),
            catalog: Catalog::load(dir.join("profiles.json")).unwrap(),
            bays: BayStore::load(dir.join("bays.json")).unwrap(),
            jobs: crate::store::JobStore::load(dir.join("jobs.json")).unwrap(),
            share: ShareStore::load(dir.join("share.json")).unwrap(),
            temps: Arc::new(RwLock::new(th)),
            motion: Arc::new(RwLock::new(mh)),
            status: Arc::new(RwLock::new(Status::default())),
            k2core: Arc::new(RwLock::new(K2CoreSnapshot::default())),
            ws_tx,
            ota_cfg: Arc::new(RwLock::new(OtaConfig {
                ota_dir: dir.join("ota"),
                state_dir: dir.join("state"),
                ..Default::default()
            })),
            ota_status: Arc::new(RwLock::new(OtaStatus::new("0.2.0"))),
            ota_cfg_path: dir.join("ota.json"),
            ota_ops: Arc::new(FakeOtaOps { safe: true }),
            gcode_root: dir.join("gcodes"),
        };
        std::fs::create_dir_all(&st.gcode_root).unwrap();
        std::fs::write(
            dir.join("profiles.json"),
            r#"[{"id":"pla-a","vendor":"Gen","name":"PLA","type":"PLA","min_temp":190,"max_temp":220,"pressure":0.04}]"#,
        )
        .unwrap();
        std::fs::write(st.gcode_root.join("cube.gcode"), "G28\n").unwrap();
        let app = build_router(st);

        // Reload profiles
        let r = app
            .clone()
            .oneshot(
                Request::post("/api/profiles/reload")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);
        let v: Value =
            serde_json::from_slice(&axum::body::to_bytes(r.into_body(), 65536).await.unwrap())
                .unwrap();
        assert_eq!(v["count"], 1);

        // GET /api/costs/settings
        let r = app
            .clone()
            .oneshot(
                Request::get("/api/costs/settings")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);

        // POST /api/costs/estimate
        let est_body = json!({
            "name": "test_frame.gcode",
            "head": "; filament used [g] = 82.5\n; filament_type = PLA\n; estimated printing time (normal mode) = 2h 15m 0s\n; bed_temperature = 60\n; nozzle_temperature = 210\n",
            "tail": ""
        });
        let r = app
            .clone()
            .oneshot(
                Request::post("/api/costs/estimate")
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from(est_body.to_string()))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);
        let est: Value =
            serde_json::from_slice(&axum::body::to_bytes(r.into_body(), 65536).await.unwrap())
                .unwrap();
        assert!((est["g"].as_f64().unwrap() - 82.5).abs() < 0.01);
        assert!((est["slicer_s"].as_f64().unwrap() - 8100.0).abs() < 0.1);
        assert_eq!(est["bed_c"], 60.0);
        assert_eq!(est["nozzle_c"], 210.0);
        assert!(est["cost"].as_f64().unwrap() > 0.0);

        // GET /api/files/gcode (safe local fallback + traversal rejected)
        let r = app
            .clone()
            .oneshot(
                Request::get("/api/files/gcode?path=cube.gcode")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::OK);
        let r_bad = app
            .clone()
            .oneshot(
                Request::get("/api/files/gcode?path=../profiles.json")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_bad.status(), StatusCode::BAD_REQUEST);

        // LightReq accepts on/level/ramp_ms and rejects empty object
        let req_level: LightReq = serde_json::from_str(r#"{"level":0.4,"ramp_ms":600}"#).unwrap();
        assert_eq!(req_level.level, Some(0.4));
        assert_eq!(req_level.ramp_ms, Some(600));
        let r_empty_light = app
            .oneshot(
                Request::post("/api/light")
                    .header(header::CONTENT_TYPE, "application/json")
                    .body(Body::from("{}"))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(r_empty_light.status(), StatusCode::BAD_REQUEST);

        // apply_k2core_overlay sets both k2core and cxws source flags
        let mut st_overlay = Status::default();
        let snap = K2CoreSnapshot {
            connected: true,
            light_off_s: Some(420),
            light_value: Some(0.5),
            faults: 1,
            fault_msg: "test fault".into(),
        };
        crate::state::apply_k2core_overlay(&mut st_overlay, &snap);
        assert_eq!(st_overlay.sources.get("k2core"), Some(&true));
        assert_eq!(st_overlay.sources.get("cxws"), Some(&true));
        assert_eq!(st_overlay.stage.light_off_s, Some(420));
        assert_eq!(st_overlay.stage.faults, 1);

        let _ = std::fs::remove_dir_all(&dir);
    }
}
