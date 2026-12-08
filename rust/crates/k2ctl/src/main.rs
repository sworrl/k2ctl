mod server;
mod state;
mod store;
mod tls;

use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use anyhow::Result;
use chrono::Utc;
use clap::Parser;
use hyper_util::rt::{TokioExecutor, TokioIo};
use hyper_util::server::conn::auto::Builder as HttpServerBuilder;
use hyper_util::service::TowerToHyperService;
use k2_ota::{
    now_iso, perform_ota_update, LiveSystemOps, OtaConfig, OtaPhase, OtaStatus, SystemOps,
    DEFAULT_OTA_DIR, DEFAULT_STATE_DIR,
};
use k2_proto::moonraker::{ws_to_http, MoonrakerClient, MoonrakerOptions};
use k2_proto::printer::{StateStore, OBJECTS};
use tokio::net::TcpListener;
use tokio::sync::{broadcast, watch, RwLock};

use crate::server::{build_router, initial_history, run_ota_check, AppState};
use crate::state::{build_status, Status};
use crate::store::{BayStore, Catalog, JobStore, MotionSample, ShareStore};
use crate::tls::load_tls_acceptor;

#[derive(Debug, Parser)]
#[command(name = "k2ctl", version, about = "OpenK2 printer web UI and REST/WS API server")]
struct Cli {
    #[arg(long, default_value = "0.0.0.0:8085")]
    listen: String,
    #[arg(long)]
    tls_listen: Option<String>,
    #[arg(long, default_value = "/mnt/UDISK/k2ctl/tls/cert.pem")]
    tls_cert: PathBuf,
    #[arg(long, default_value = "/mnt/UDISK/k2ctl/tls/key.pem")]
    tls_key: PathBuf,
    #[arg(long, default_value = "ws://127.0.0.1:7125/websocket")]
    moonraker: String,
    #[arg(long, default_value = "http://127.0.0.1:8086")]
    k2cam: String,
    #[arg(long, default_value = "/mnt/UDISK/k2ctl")]
    data_dir: PathBuf,
    #[arg(long, default_value = DEFAULT_STATE_DIR)]
    ota_state_dir: PathBuf,
    #[arg(long, default_value = DEFAULT_OTA_DIR)]
    ota_dir: PathBuf,
    #[arg(long, default_value = "/mnt/UDISK/printer_data/gcodes")]
    gcodes_dir: PathBuf,
}

#[tokio::main]
async fn main() -> Result<()> {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| "k2ctl=info".into()),
        )
        .init();

    let cli = Cli::parse();
    std::fs::create_dir_all(&cli.data_dir)?;

    let moon_http_url = ws_to_http(&cli.moonraker);
    let moon = MoonrakerClient::new(MoonrakerOptions {
        ws_url: cli.moonraker.clone(),
        http_url: moon_http_url.clone(),
        agent_name: "k2ctl".into(),
        ..Default::default()
    });
    let state_store = Arc::new(StateStore::new());

    let catalog = Catalog::load(cli.data_dir.join("profiles.json"))?;
    let bays = BayStore::load(cli.data_dir.join("bays.json"))?;
    let jobs = JobStore::load(cli.data_dir.join("jobs.json"))?;
    let share = ShareStore::load(cli.data_dir.join("share.json"))?;
    let (temps_init, motion_init) = initial_history();
    let (ws_tx, _) = broadcast::channel(64);

    let ota_cfg_path = cli.data_dir.join("ota.json");
    let mut ota_cfg = if ota_cfg_path.exists() {
        std::fs::read(&ota_cfg_path)
            .ok()
            .and_then(|b| serde_json::from_slice::<OtaConfig>(&b).ok())
            .unwrap_or_default()
    } else {
        OtaConfig::default()
    };
    ota_cfg.ota_dir = cli.ota_dir.clone();
    ota_cfg.state_dir = cli.ota_state_dir.clone();

    let ota_ops: Arc<dyn SystemOps> = Arc::new(LiveSystemOps::new(moon_http_url.clone()));
    let mut ota_status = OtaStatus::new(env!("CARGO_PKG_VERSION"));
    ota_status.active_slot = k2_ota::detect_active_slot(ota_ops.as_ref()).await.ok();
    ota_status.pending_verification = k2_ota::load_pending(&ota_cfg.state_dir)
        .await
        .ok()
        .flatten();

    let http = reqwest::Client::builder()
        .timeout(Duration::from_secs(60))
        .user_agent(concat!("k2ctl/", env!("CARGO_PKG_VERSION")))
        .build()?;

    let state = AppState {
        moon: Arc::clone(&moon),
        moon_http_url,
        k2cam_base: cli.k2cam.clone(),
        http,
        catalog,
        bays,
        jobs,
        share,
        temps: Arc::new(RwLock::new(temps_init)),
        motion: Arc::new(RwLock::new(motion_init)),
        status: Arc::new(RwLock::new(Status::default())),
        ws_tx,
        ota_cfg: Arc::new(RwLock::new(ota_cfg)),
        ota_status: Arc::new(RwLock::new(ota_status)),
        ota_cfg_path,
        ota_ops,
        gcode_root: cli.gcodes_dir.clone(),
    };

    let (shutdown_tx, shutdown_rx) = watch::channel(false);

    let sub_moon = Arc::clone(&moon);
    let sub_store = Arc::clone(&state_store);
    moon.set_on_connect(move || {
        let m = Arc::clone(&sub_moon);
        let s = Arc::clone(&sub_store);
        tokio::spawn(async move {
            subscribe_objects(&m, &s).await;
        });
    })
    .await;

    let nfy_moon = Arc::clone(&moon);
    let nfy_store = Arc::clone(&state_store);
    moon.set_on_notify(move |method, params| match method.as_str() {
        "notify_status_update" => {
            if let Some(map) = params
                .as_array()
                .and_then(|a| a.first())
                .and_then(|v| v.as_object())
            {
                nfy_store.merge(map);
            }
        }
        "notify_klippy_ready" => {
            let m = Arc::clone(&nfy_moon);
            let s = Arc::clone(&nfy_store);
            tokio::spawn(async move {
                subscribe_objects(&m, &s).await;
            });
        }
        "notify_klippy_shutdown" => {
            if let Some(m) = serde_json::json!({"webhooks": {"state": "shutdown"}}).as_object() {
                nfy_store.merge(m);
            }
        }
        _ => {}
    })
    .await;

    let moon_runner = Arc::clone(&moon);
    let moon_shutdown = shutdown_rx.clone();
    tokio::spawn(async move {
        moon_runner.run(moon_shutdown).await;
    });

    let poll_state = state.clone();
    let poll_store = Arc::clone(&state_store);
    let mut poll_shutdown = shutdown_rx.clone();
    tokio::spawn(async move {
        let mut ticker = tokio::time::interval(Duration::from_secs(1));
        loop {
            tokio::select! {
                _ = ticker.tick() => {
                    let sn = poll_store.snapshot();
                    let connected = poll_state.moon.is_connected();
                    let next = {
                        let prev = poll_state.status.read().await;
                        build_status(&prev, &sn, connected, &poll_state.catalog, &poll_state.bays)
                    };
                    let now_unix = Utc::now().timestamp();
                    {
                        let mut th = poll_state.temps.write().await;
                        let mut sample_map = HashMap::new();
                        for (k, t) in &next.temps {
                            sample_map.insert(k.clone(), [t.actual, t.target]);
                        }
                        if next.chamber.temp > 0.0 {
                            let target = next.chamber.heater.as_ref().map(|h| h.target).unwrap_or(0.0);
                            sample_map.insert("chamber".into(), [next.chamber.temp, target]);
                        }
                        th.push(now_unix, sample_map);
                    }
                    let pos = sn.get("motion_report", "live_position")
                        .and_then(|v| v.as_array())
                        .cloned()
                        .unwrap_or_default();
                    if pos.len() >= 3 {
                        let vel = sn.num("motion_report", "live_velocity");
                        let mut mh = poll_state.motion.write().await;
                        mh.push(MotionSample {
                            t: now_unix,
                            at: now_iso(),
                            x: pos[0].as_f64().unwrap_or(0.0),
                            y: pos[1].as_f64().unwrap_or(0.0),
                            z: pos[2].as_f64().unwrap_or(0.0),
                            v: vel,
                        });
                    }
                    let nozzle_c = next.temps.get("nozzle").map(|t| t.actual).unwrap_or(0.0);
                    let bed_c = next.temps.get("bed").map(|t| t.actual).unwrap_or(0.0);
                    let fil_mm = sn.num("print_stats", "filament_used");
                    poll_state.jobs.record_tick(
                        &next.job.file,
                        &next.job.state,
                        next.job.elapsed_s as f64,
                        fil_mm,
                        bed_c,
                        nozzle_c,
                    );

                    if let Ok(json_str) = serde_json::to_string(&next) {
                        let _ = poll_state.ws_tx.send(json_str);
                    }
                    *poll_state.status.write().await = next;
                }
                _ = poll_shutdown.changed() => break,
            }
        }
    });

    let ota_state = state.clone();
    let mut ota_shutdown = shutdown_rx.clone();
    tokio::spawn(async move {
        tokio::time::sleep(Duration::from_secs(60)).await;
        loop {
            let cfg = ota_state.ota_cfg.read().await.clone();
            if cfg.enabled {
                if let Ok(Some(manifest)) = run_ota_check(&ota_state).await {
                    if cfg.auto_apply {
                        let cur_ver = ota_state.ota_status.read().await.current_version.clone();
                        match perform_ota_update(
                            &ota_state.http,
                            ota_state.ota_ops.as_ref(),
                            &cfg,
                            &cur_ver,
                            &manifest,
                            true,
                        )
                        .await
                        {
                            Ok(_) => {
                                let mut g = ota_state.ota_status.write().await;
                                g.phase = OtaPhase::PendingReboot;
                            }
                            Err(e) => {
                                tracing::warn!("auto-OTA skipped/failed: {e}");
                            }
                        }
                    }
                }
            }
            let sleep_hours = cfg.check_interval_hours.max(1);
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_secs(sleep_hours * 3600)) => {}
                _ = ota_shutdown.changed() => break,
            }
        }
    });

    let router = build_router(state.clone());
    let http_listener = TcpListener::bind(&cli.listen).await?;
    tracing::info!("k2ctl listening on http://{}", cli.listen);

    if let Some(tls_addr) = &cli.tls_listen {
        if cli.tls_cert.exists() && cli.tls_key.exists() {
            match load_tls_acceptor(&cli.tls_cert, &cli.tls_key) {
                Ok(acceptor) => {
                    let tls_listener = TcpListener::bind(tls_addr).await?;
                    tracing::info!("k2ctl listening on https://{}", tls_addr);
                    let tls_router = router.clone();
                    tokio::spawn(async move {
                        loop {
                            let Ok((stream, _)) = tls_listener.accept().await else {
                                break;
                            };
                            let acceptor = acceptor.clone();
                            let svc = tls_router.clone();
                            tokio::spawn(async move {
                                let Ok(tls_stream) = acceptor.accept(stream).await else {
                                    return;
                                };
                                let io = TokioIo::new(tls_stream);
                                let hyper_svc = TowerToHyperService::new(svc);
                                let _ = HttpServerBuilder::new(TokioExecutor::new())
                                    .serve_connection(io, hyper_svc)
                                    .await;
                            });
                        }
                    });
                }
                Err(e) => tracing::warn!("TLS disabled ({e})"),
            }
        }
    }

    axum::serve(http_listener, router)
        .with_graceful_shutdown(async move {
            let _ = tokio::signal::ctrl_c().await;
            let _ = shutdown_tx.send(true);
        })
        .await?;

    Ok(())
}

async fn subscribe_objects(moon: &Arc<MoonrakerClient>, store: &Arc<StateStore>) {
    let timeout = Duration::from_secs(10);
    let Ok(list) = moon.call("printer.objects.list", None, timeout).await else {
        return;
    };
    let avail: Vec<String> = list
        .get("objects")
        .and_then(|v| v.as_array())
        .map(|a| {
            a.iter()
                .filter_map(|x| x.as_str().map(String::from))
                .collect()
        })
        .unwrap_or_default();
    let mut objs = serde_json::Map::new();
    for &o in OBJECTS {
        if avail.iter().any(|x| x == o) {
            objs.insert(o.into(), serde_json::Value::Null);
        }
    }
    if let Ok(res) = moon
        .call(
            "printer.objects.subscribe",
            Some(serde_json::json!({ "objects": objs })),
            timeout,
        )
        .await
    {
        store.reset();
        if let Some(status) = res.get("status").and_then(|v| v.as_object()) {
            store.merge(status);
        }
    }
}
