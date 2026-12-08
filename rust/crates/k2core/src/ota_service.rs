use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};

use k2_ota::{
    check_for_update, detect_active_slot, load_pending, manual_rollback, now_iso,
    perform_ota_update, verify_boot, BootHealth, BootVerifyOutcome, LiveSystemOps, OtaConfig,
    OtaManifest, OtaPhase, OtaStatus, Slot, SystemOps,
};
use serde_json::{json, Value};

use crate::config::Config;

pub struct OtaManager {
    pub version: String,
    cfg: Mutex<OtaConfig>,
    status: Mutex<OtaStatus>,
    http: reqwest::Client,
    moonraker_http: String,
    busy_op: tokio::sync::Mutex<()>,
}

impl OtaManager {
    pub fn new(version: impl Into<String>, cfg: OtaConfig, moonraker_ws_url: &str) -> Arc<Self> {
        let ver = version.into();
        let http = reqwest::Client::builder()
            .timeout(std::time::Duration::from_secs(300))
            .build()
            .unwrap_or_default();
        let moon_http = k2_proto::moonraker::ws_to_http(moonraker_ws_url);
        Arc::new(Self {
            version: ver.clone(),
            cfg: Mutex::new(cfg),
            status: Mutex::new(OtaStatus::new(ver)),
            http,
            moonraker_http: moon_http,
            busy_op: tokio::sync::Mutex::new(()),
        })
    }

    pub fn config(&self) -> OtaConfig {
        self.cfg.lock().unwrap().clone()
    }

    pub fn update_config(&self, cfg_path: Option<&str>, patch: &Value) -> anyhow::Result<OtaConfig> {
        let mut next = self.cfg.lock().unwrap().clone();
        let mut map = std::collections::HashMap::new();
        if let Some(v) = patch.get("enabled").and_then(|v| v.as_bool()) {
            next.enabled = v;
            map.insert("enabled".into(), json!(v));
        }
        if let Some(v) = patch.get("auto_apply").and_then(|v| v.as_bool()) {
            next.auto_apply = v;
            map.insert("auto_apply".into(), json!(v));
        }
        if let Some(v) = patch.get("check_interval_hours").and_then(|v| v.as_u64()) {
            let clamped = v.clamp(1, 720);
            next.check_interval_hours = clamped;
            map.insert("check_interval_hours".into(), json!(clamped));
        }
        if let Some(v) = patch.get("manifest_url").and_then(|v| v.as_str()) {
            if !v.starts_with("https://") && !v.starts_with("http://") {
                anyhow::bail!("manifest_url must be http:// or https://");
            }
            next.manifest_url = v.to_string();
            map.insert("manifest_url".into(), json!(v));
        }
        if let Some(v) = patch.get("channel").and_then(|v| v.as_str()) {
            next.channel = v.to_string();
            map.insert("channel".into(), json!(v));
        }
        if let Some(p) = cfg_path {
            if !map.is_empty() {
                Config::patch(Path::new(p), "ota", &map)?;
            }
        }
        *self.cfg.lock().unwrap() = next.clone();
        Ok(next)
    }

    pub async fn status(&self) -> OtaStatus {
        let cfg = self.config();
        let ops = LiveSystemOps::new(&self.moonraker_http);
        let slot = detect_active_slot(&ops).await.ok();
        let pending = load_pending(&cfg.state_dir).await.ok().flatten();
        let mut st = self.status.lock().unwrap().clone();
        st.active_slot = slot;
        st.pending_verification = pending;
        st
    }

    pub async fn check(&self) -> anyhow::Result<Option<OtaManifest>> {
        let _guard = self.busy_op.lock().await;
        let cfg = self.config();
        {
            let mut st = self.status.lock().unwrap();
            st.phase = OtaPhase::Checking;
            st.last_error = None;
        }
        match check_for_update(&self.http, &cfg, &self.version).await {
            Ok(Some(manifest)) => {
                let mut st = self.status.lock().unwrap();
                st.phase = OtaPhase::Available;
                st.available = Some(manifest.clone());
                st.last_check = Some(now_iso());
                st.last_error = None;
                Ok(Some(manifest))
            }
            Ok(None) => {
                let mut st = self.status.lock().unwrap();
                st.phase = OtaPhase::Idle;
                st.available = None;
                st.last_check = Some(now_iso());
                st.last_error = None;
                Ok(None)
            }
            Err(e) => {
                let mut st = self.status.lock().unwrap();
                st.phase = OtaPhase::Error;
                st.last_check = Some(now_iso());
                st.last_error = Some(e.to_string());
                Err(e.into())
            }
        }
    }

    pub async fn apply(
        &self,
        local_img: Option<&str>,
        version: Option<&str>,
        reboot: bool,
    ) -> anyhow::Result<k2_ota::ApplyReport> {
        let _guard = self.busy_op.lock().await;
        let cfg = self.config();
        let ops = LiveSystemOps::new(&self.moonraker_http);

        // Always enforce Moonraker idle+heaters-off check before updating.
        let snap = ops.safety_snapshot().await?;
        snap.check_safe()?;

        if let Some(path_str) = local_img {
            {
                let mut st = self.status.lock().unwrap();
                st.phase = OtaPhase::Applying;
                st.last_error = None;
            }
            let target_ver = version.unwrap_or("local");
            let res = k2_ota::apply_image(
                &ops,
                Path::new(path_str),
                &self.version,
                target_ver,
                &cfg.state_dir,
                reboot,
            )
            .await;
            match res {
                Ok(rep) => {
                    let mut st = self.status.lock().unwrap();
                    st.phase = if reboot {
                        OtaPhase::PendingReboot
                    } else {
                        OtaPhase::Idle
                    };
                    Ok(rep)
                }
                Err(e) => {
                    let mut st = self.status.lock().unwrap();
                    st.phase = OtaPhase::Error;
                    st.last_error = Some(e.to_string());
                    Err(e.into())
                }
            }
        } else {
            let manifest = {
                let avail = self.status.lock().unwrap().available.clone();
                if let Some(m) = avail {
                    m
                } else {
                    check_for_update(&self.http, &cfg, &self.version)
                        .await?
                        .ok_or_else(|| anyhow::anyhow!("no update available"))?
                }
            };
            {
                let mut st = self.status.lock().unwrap();
                st.phase = OtaPhase::Downloading;
                st.last_error = None;
            }
            match perform_ota_update(&self.http, &ops, &cfg, &self.version, &manifest, reboot).await
            {
                Ok(rep) => {
                    let mut st = self.status.lock().unwrap();
                    st.phase = if reboot {
                        OtaPhase::PendingReboot
                    } else {
                        OtaPhase::Idle
                    };
                    Ok(rep)
                }
                Err(e) => {
                    let mut st = self.status.lock().unwrap();
                    st.phase = OtaPhase::Error;
                    st.last_error = Some(e.to_string());
                    Err(e.into())
                }
            }
        }
    }

    pub async fn rollback(&self) -> anyhow::Result<Slot> {
        let _guard = self.busy_op.lock().await;
        let cfg = self.config();
        let ops = LiveSystemOps::new(&self.moonraker_http);
        Ok(manual_rollback(&ops, &cfg.state_dir).await?)
    }

    pub async fn verify_on_boot(&self, klipper_ready: bool, moonraker_ok: bool) -> Option<BootVerifyOutcome> {
        let cfg = self.config();
        let ops = LiveSystemOps::new(&self.moonraker_http);
        let health = BootHealth {
            klipper_ready,
            moonraker_ok,
            k2core_ok: true,
            k2ctl_ok: true,
        };
        verify_boot(&ops, &cfg.state_dir, health, true).await.ok()
    }

    pub fn spawn_background(self: &Arc<Self>, shutdown: tokio::sync::watch::Receiver<bool>) {
        let me = Arc::clone(self);
        tokio::spawn(async move {
            // Brief startup settle before checking boot health or remote manifest.
            tokio::time::sleep(std::time::Duration::from_secs(20)).await;
            let ops = LiveSystemOps::new(&me.moonraker_http);
            let _ = me.check_if_idle(&ops).await;

            loop {
                if *shutdown.borrow() {
                    break;
                }
                let hours = me.config().check_interval_hours.max(1);
                tokio::time::sleep(std::time::Duration::from_secs(hours * 3600)).await;
                if *shutdown.borrow() {
                    break;
                }
                let _ = me.check_if_idle(&ops).await;
            }
        });
    }

    async fn check_if_idle(&self, ops: &dyn SystemOps) -> anyhow::Result<()> {
        let cfg = self.config();
        if !cfg.enabled {
            return Ok(());
        }
        let Ok(snap) = ops.safety_snapshot().await else {
            return Ok(());
        };
        if snap.check_safe().is_err() {
            return Ok(());
        }
        if let Ok(Some(manifest)) = self.check().await {
            if self.config().auto_apply {
                tracing::info!("ota: auto-applying release {}", manifest.version);
                let _ = self.apply(None, None, true).await;
            }
        }
        Ok(())
    }
}

#[allow(dead_code)]
fn _path_check(_p: PathBuf) {}
