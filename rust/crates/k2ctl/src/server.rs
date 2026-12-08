use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use axum::body::Body;
use axum::extract::ws::{Message, WebSocket, WebSocketUpgrade};
use axum::extract::{Path as AxumPath, State};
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

use crate::state::{compute_fan_ctrl, recommend_fans, Status};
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
    pub moon_http_url: String,
    pub k2cam_base: String,
    pub http: reqwest::Client,
    pub catalog: Arc<Catalog>,
    pub bays: Arc<BayStore>,
    pub jobs: Arc<crate::store::JobStore>,
    pub share: Arc<ShareStore>,
    pub temps: Arc<RwLock<TempHistoryStore>>,
    pub motion: Arc<RwLock<MotionHistoryStore>>,
    pub status: Arc<RwLock<Status>>,
    pub ws_tx: broadcast::Sender<String>,
    pub ota_cfg: Arc<RwLock<OtaConfig>>,
    pub ota_status: Arc<RwLock<OtaStatus>>,
    pub ota_cfg_path: PathBuf,
    pub ota_ops: Arc<dyn SystemOps>,
    pub gcode_root: PathBuf,
}

pub fn build_router(state: AppState) -> Router {
    Router::new()
        .route("/api/status", get(get_status))
        .route("/api/ws", get(ws_handler))
        .route("/api/profiles", get(get_profiles).post(upsert_profile))
        .route("/api/profiles/:id", axum::routing::delete(delete_profile))
        .route("/api/temps/history", get(get_temps_history))
        .route("/api/files", get(get_files))
        .route("/api/motion", get(get_motion))
        .route("/api/chamber", post(post_chamber))
        .route("/api/cfs/:box/:slot/material", post(post_cfs_material))
        .route("/api/print/:action", post(post_print_action))
        .route("/api/light", post(post_light))
        .route("/api/fans", get(get_fans).post(post_fans))
        .route("/api/fans/recommended", post(post_fans_recommended))
        .route("/api/jobs", get(get_jobs))
        .route("/api/costs/settings", post(post_cost_settings))
        .route("/api/gcode", post(post_gcode))
        .route("/api/share", get(get_share).post(post_share))
        .route("/api/share/link", post(post_share_link).delete(delete_share_link))
        .route("/api/share/test", post(post_share_test))
        .route("/api/camera/offer", post(post_camera_offer))
        .route("/api/camera/snapshot.jpg", get(get_camera_snapshot))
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
            notes: req.notes.unwrap_or_default(),
        })
        .map_err(|e| api_error(StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;

    if st.moon.is_connected() && st.moon.has_remote_methods() {
        let _ = st
            .moon
            .call(
                "k2core.cfs_set_material",
                Some(json!({
                    "box": box_id,
                    "slot": slot,
                    "profile": profile_id,
                    "vendor": req.vendor,
                    "name": req.name,
                    "type": req.material_type,
                    "color": req.color,
                })),
                Duration::from_secs(5),
            )
            .await;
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
    on: bool,
}

async fn post_light(
    State(st): State<AppState>,
    Json(req): Json<LightReq>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let mut err_msg = None;
    if st.moon.has_remote_methods() {
        if let Err(e) = st
            .moon
            .call(
                "k2core.set_light",
                Some(json!({ "on": req.on })),
                Duration::from_secs(5),
            )
            .await
        {
            err_msg = Some(e.to_string());
        } else {
            let mut g = st.status.write().await;
            g.light = req.on;
            g.stage.light = req.on;
            return Ok(Json(json!({ "ok": true })));
        }
    }
    let val = if req.on { 1 } else { 0 };
    if st
        .moon
        .script(&format!("SET_PIN PIN=LED VALUE={val}"), Duration::from_secs(5))
        .await
        .is_ok()
    {
        let mut g = st.status.write().await;
        g.light = req.on;
        g.stage.light = req.on;
        return Ok(Json(json!({ "ok": true })));
    }
    Err(api_error(
        StatusCode::BAD_GATEWAY,
        err_msg.unwrap_or_else(|| "unable to set light via k2core or Moonraker".into()),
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
    let url = format!("{}/offer", st.k2cam_base.trim_end_matches('/'));
    let resp = st
        .http
        .post(&url)
        .header(reqwest::header::CONTENT_TYPE, "application/json")
        .body(body)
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
        .header(header::CONTENT_TYPE, "application/json")
        .body(Body::from(bytes))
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
    Json(json!({
        "status": status,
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
        fn swupdate_check<'a>(&'a self, _img: &'a Path) -> BoxFuture<'a, k2_ota::Result<()>> {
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
            moon_http_url: "http://127.0.0.1:7125".into(),
            k2cam_base: "http://127.0.0.1:8086".into(),
            http: reqwest::Client::new(),
            catalog: Catalog::load(dir.join("profiles.json")).unwrap(),
            bays: BayStore::load(dir.join("bays.json")).unwrap(),
            jobs: crate::store::JobStore::load(dir.join("jobs.json")).unwrap(),
            share: ShareStore::load(dir.join("share.json")).unwrap(),
            temps: Arc::new(RwLock::new(th)),
            motion: Arc::new(RwLock::new(mh)),
            status: Arc::new(RwLock::new(Status::default())),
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
}
