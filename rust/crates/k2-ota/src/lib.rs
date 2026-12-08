pub mod manifest;
pub mod rollback;
pub mod swupdate;

use std::path::PathBuf;

use chrono::Utc;
use serde::{Deserialize, Serialize};
use thiserror::Error;

pub use manifest::{
    check_min_version, download_and_verify, fetch_manifest, is_newer, OtaManifest, SemVer,
    DEFAULT_GITHUB_MANIFEST_URL,
};
pub use rollback::{
    clear_pending, load_pending, manual_rollback, verify_boot, BootHealth, BootVerifyOutcome,
    OtaPending, MAX_BOOT_ATTEMPTS,
};
pub use swupdate::{
    apply_image, detect_active_slot, set_boot_slot, ApplyReport, LiveSystemOps, OtaSafetySnapshot,
    Slot, SystemOps,
};

pub const DEFAULT_OTA_DIR: &str = "/mnt/UDISK/openk2/ota";
pub const DEFAULT_STATE_DIR: &str = "/mnt/UDISK/openk2/state";

#[derive(Debug, Error)]
pub enum OtaError {
    #[error("HTTP request failed: {0}")]
    Http(#[from] reqwest::Error),
    #[error("I/O error: {0}")]
    Io(#[from] std::io::Error),
    #[error("JSON error: {0}")]
    Json(#[from] serde_json::Error),
    #[error("invalid OTA manifest: {0}")]
    InvalidManifest(String),
    #[error("checksum mismatch: expected {expected}, got {actual}")]
    ChecksumMismatch { expected: String, actual: String },
    #[error("safety interlock rejected OTA: {0}")]
    UnsafeState(String),
    #[error("OTA command failed: {0}")]
    CommandFailed(String),
}

pub type Result<T> = std::result::Result<T, OtaError>;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OtaConfig {
    pub enabled: bool,
    pub check_interval_hours: u64,
    pub manifest_url: String,
    pub auto_apply: bool,
    pub channel: String,
    pub ota_dir: PathBuf,
    pub state_dir: PathBuf,
}

impl Default for OtaConfig {
    fn default() -> Self {
        Self {
            enabled: true,
            check_interval_hours: 12,
            manifest_url: DEFAULT_GITHUB_MANIFEST_URL.to_string(),
            auto_apply: false,
            channel: "stable".to_string(),
            ota_dir: PathBuf::from(DEFAULT_OTA_DIR),
            state_dir: PathBuf::from(DEFAULT_STATE_DIR),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum OtaPhase {
    Idle,
    Checking,
    Available,
    Downloading,
    Verifying,
    Applying,
    PendingReboot,
    Error,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct OtaStatus {
    pub current_version: String,
    pub active_slot: Option<Slot>,
    pub phase: OtaPhase,
    pub available: Option<OtaManifest>,
    pub pending_verification: Option<OtaPending>,
    pub last_check: Option<String>,
    pub download_progress: Option<f64>,
    pub last_error: Option<String>,
}

impl OtaStatus {
    pub fn new(current_version: impl Into<String>) -> Self {
        Self {
            current_version: current_version.into(),
            active_slot: None,
            phase: OtaPhase::Idle,
            available: None,
            pending_verification: None,
            last_check: None,
            download_progress: None,
            last_error: None,
        }
    }
}

pub async fn check_for_update(
    client: &reqwest::Client,
    cfg: &OtaConfig,
    current_version: &str,
) -> Result<Option<OtaManifest>> {
    let manifest = fetch_manifest(client, &cfg.manifest_url).await?;
    check_min_version(&manifest, current_version)?;
    if is_newer(&manifest.version, current_version)? {
        Ok(Some(manifest))
    } else {
        Ok(None)
    }
}

pub async fn perform_ota_update(
    client: &reqwest::Client,
    ops: &dyn SystemOps,
    cfg: &OtaConfig,
    current_version: &str,
    manifest: &OtaManifest,
    reboot_after: bool,
) -> Result<ApplyReport> {
    check_min_version(manifest, current_version)?;
    let snap = ops.safety_snapshot().await?;
    snap.check_safe()?;

    let filename = format!("openk2-{}.img", manifest.version);
    let img_path = cfg.ota_dir.join(filename);
    download_and_verify(client, &manifest.img_url, &manifest.sha256, &img_path, |_, _| {}).await?;

    apply_image(
        ops,
        &img_path,
        current_version,
        &manifest.version,
        &cfg.state_dir,
        reboot_after,
    )
    .await
}

pub fn now_iso() -> String {
    Utc::now().to_rfc3339()
}

#[cfg(test)]
mod tests {
    use std::collections::HashMap;
    use std::path::Path;
    use std::sync::{Arc, Mutex};

    use axum::extract::State;
    use axum::routing::get;
    use axum::Router;
    use sha2::{Digest, Sha256};

    use super::*;
    use crate::swupdate::BoxFuture;

    #[derive(Clone, Default)]
    struct MockState {
        env: HashMap<String, String>,
        safety: Option<OtaSafetySnapshot>,
        check_should_fail: bool,
        apply_should_fail: bool,
        applied_selections: Vec<String>,
        reboot_count: usize,
    }

    #[derive(Clone)]
    struct MockOps {
        inner: Arc<Mutex<MockState>>,
    }

    impl MockOps {
        fn new(slot: Slot) -> Self {
            let mut env = HashMap::new();
            env.insert(
                "boot_partition".into(),
                slot.boot_partition().into(),
            );
            env.insert(
                "root_partition".into(),
                slot.root_partition().into(),
            );
            Self {
                inner: Arc::new(Mutex::new(MockState {
                    env,
                    safety: Some(OtaSafetySnapshot {
                        printer_state: "ready".into(),
                        extruder_target: 0.0,
                        bed_target: 0.0,
                        chamber_target: 0.0,
                    }),
                    ..Default::default()
                })),
            }
        }
    }

    impl SystemOps for MockOps {
        fn fw_printenv<'a>(&'a self, key: &'a str) -> BoxFuture<'a, Result<String>> {
            Box::pin(async move {
                let g = self.inner.lock().unwrap();
                g.env
                    .get(key)
                    .cloned()
                    .ok_or_else(|| OtaError::CommandFailed(format!("missing env {key}")))
            })
        }

        fn fw_setenv<'a>(&'a self, key: &'a str, val: &'a str) -> BoxFuture<'a, Result<()>> {
            Box::pin(async move {
                let mut g = self.inner.lock().unwrap();
                g.env.insert(key.to_string(), val.to_string());
                Ok(())
            })
        }

        fn swupdate_check<'a>(
            &'a self,
            _img_path: &'a Path,
            _selection: &'a str,
        ) -> BoxFuture<'a, Result<()>> {
            Box::pin(async move {
                let g = self.inner.lock().unwrap();
                if g.check_should_fail {
                    Err(OtaError::CommandFailed("bad sw-description".into()))
                } else {
                    Ok(())
                }
            })
        }

        fn swupdate_apply<'a>(
            &'a self,
            _img_path: &'a Path,
            selection: &'a str,
        ) -> BoxFuture<'a, Result<()>> {
            Box::pin(async move {
                let mut g = self.inner.lock().unwrap();
                if g.apply_should_fail {
                    return Err(OtaError::CommandFailed("swupdate write error".into()));
                }
                g.applied_selections.push(selection.to_string());
                if selection.ends_with("next_B") {
                    g.env.insert("boot_partition".into(), "bootB".into());
                    g.env.insert("root_partition".into(), "rootfsB".into());
                } else {
                    g.env.insert("boot_partition".into(), "bootA".into());
                    g.env.insert("root_partition".into(), "rootfsA".into());
                }
                Ok(())
            })
        }

        fn safety_snapshot<'a>(&'a self) -> BoxFuture<'a, Result<OtaSafetySnapshot>> {
            Box::pin(async move {
                let g = self.inner.lock().unwrap();
                g.safety
                    .clone()
                    .ok_or_else(|| OtaError::UnsafeState("moonraker offline".into()))
            })
        }

        fn reboot<'a>(&'a self) -> BoxFuture<'a, Result<()>> {
            Box::pin(async move {
                let mut g = self.inner.lock().unwrap();
                g.reboot_count += 1;
                Ok(())
            })
        }
    }

    #[test]
    fn test_semver_comparison() {
        assert!(is_newer("0.2.0", "0.1.9").unwrap());
        assert!(is_newer("v1.0.0", "0.9.9").unwrap());
        assert!(!is_newer("0.2.0", "0.2.0").unwrap());
        assert!(!is_newer("0.1.9", "0.2.0").unwrap());
        assert!(is_newer("1.1.7.1", "1.1.7.0").unwrap());
    }

    #[test]
    fn test_safety_interlock_rejects_printing_and_heaters() {
        let idle = OtaSafetySnapshot {
            printer_state: "ready".into(),
            extruder_target: 0.0,
            bed_target: 0.0,
            chamber_target: 0.0,
        };
        assert!(idle.check_safe().is_ok());

        let printing = OtaSafetySnapshot {
            printer_state: "printing".into(),
            ..idle.clone()
        };
        assert!(matches!(printing.check_safe(), Err(OtaError::UnsafeState(_))));

        let paused = OtaSafetySnapshot {
            printer_state: "paused".into(),
            ..idle.clone()
        };
        assert!(matches!(paused.check_safe(), Err(OtaError::UnsafeState(_))));

        let hot_nozzle = OtaSafetySnapshot {
            extruder_target: 210.0,
            ..idle.clone()
        };
        assert!(matches!(hot_nozzle.check_safe(), Err(OtaError::UnsafeState(_))));

        let hot_bed = OtaSafetySnapshot {
            bed_target: 60.0,
            ..idle
        };
        assert!(matches!(hot_bed.check_safe(), Err(OtaError::UnsafeState(_))));
    }

    #[tokio::test]
    async fn test_download_sha256_verification() {
        let payload = b"synthetic-swu-cpio-image-bytes".to_vec();
        let good_sha = hex::encode(Sha256::digest(&payload));

        let app = Router::new()
            .route(
                "/test.img",
                get(|State(data): State<Vec<u8>>| async move { data }),
            )
            .with_state(payload.clone());

        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });

        let client = reqwest::Client::new();
        let tmp_dir = std::env::temp_dir().join(format!("k2_ota_dl_{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&tmp_dir);
        let dest = tmp_dir.join("fw.img");

        // Mismatch must fail and delete partial file
        let bad_sha = "0".repeat(64);
        let url = format!("http://{addr}/test.img");
        let err = download_and_verify(&client, &url, &bad_sha, &dest, |_, _| {})
            .await
            .unwrap_err();
        assert!(matches!(err, OtaError::ChecksumMismatch { .. }));
        assert!(!dest.exists());

        // Matching digest succeeds
        let written = download_and_verify(&client, &url, &good_sha, &dest, |_, _| {})
            .await
            .unwrap();
        assert_eq!(written, payload.len() as u64);
        assert!(dest.exists());
        let _ = std::fs::remove_dir_all(&tmp_dir);
    }

    #[tokio::test]
    async fn test_slot_ab_selection_and_rollback() {
        let tmp_dir = std::env::temp_dir().join(format!("k2_ota_slot_{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&tmp_dir);
        std::fs::create_dir_all(&tmp_dir).unwrap();
        let img = tmp_dir.join("openk2-0.2.1.img");
        std::fs::write(&img, b"dummy").unwrap();

        // Start on slot A -> apply switches to B and writes ota_pending.json
        let ops = MockOps::new(Slot::A);
        let rep = apply_image(&ops, &img, "0.2.0", "0.2.1", &tmp_dir, true)
            .await
            .unwrap();
        assert_eq!(rep.from_slot, Slot::A);
        assert_eq!(rep.to_slot, Slot::B);
        assert_eq!(rep.selection, "stable,now_A_next_B");
        assert_eq!(ops.inner.lock().unwrap().reboot_count, 1);
        assert_eq!(detect_active_slot(&ops).await.unwrap(), Slot::B);

        // Unhealthy boots 1 and 2 stay on RetryLater
        let bad_health = BootHealth {
            klipper_ready: false,
            moonraker_ok: true,
            k2core_ok: true,
            k2ctl_ok: true,
        };
        assert!(matches!(
            verify_boot(&ops, &tmp_dir, bad_health.clone(), false)
                .await
                .unwrap(),
            BootVerifyOutcome::RetryLater { attempts: 1, .. }
        ));
        assert!(matches!(
            verify_boot(&ops, &tmp_dir, bad_health.clone(), false)
                .await
                .unwrap(),
            BootVerifyOutcome::RetryLater { attempts: 2, .. }
        ));

        // 3rd failed boot flips U-Boot env back to slot A
        let rb = verify_boot(&ops, &tmp_dir, bad_health, true)
            .await
            .unwrap();
        assert!(matches!(
            rb,
            BootVerifyOutcome::RolledBack {
                from_slot: Slot::B,
                to_slot: Slot::A,
                ..
            }
        ));
        assert_eq!(detect_active_slot(&ops).await.unwrap(), Slot::A);
        assert!(load_pending(&tmp_dir).await.unwrap().is_none());

        // Now test B -> A healthy commit
        let ops_b = MockOps::new(Slot::B);
        let rep_b = apply_image(&ops_b, &img, "0.2.0", "0.2.1", &tmp_dir, true)
            .await
            .unwrap();
        assert_eq!(rep_b.selection, "stable,now_B_next_A");
        let ok_health = BootHealth {
            klipper_ready: true,
            moonraker_ok: true,
            k2core_ok: true,
            k2ctl_ok: true,
        };
        let committed = verify_boot(&ops_b, &tmp_dir, ok_health, false)
            .await
            .unwrap();
        assert_eq!(
            committed,
            BootVerifyOutcome::Committed {
                slot: Slot::A,
                version: "0.2.1".into()
            }
        );
        assert!(load_pending(&tmp_dir).await.unwrap().is_none());

        let _ = std::fs::remove_dir_all(&tmp_dir);
    }
}
