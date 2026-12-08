use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};

use crate::swupdate::{detect_active_slot, set_boot_slot, Slot, SystemOps};
use crate::Result;

pub const MAX_BOOT_ATTEMPTS: u32 = 3;
pub const PENDING_FILENAME: &str = "ota_pending.json";

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct OtaPending {
    pub from_slot: Slot,
    pub to_slot: Slot,
    pub previous_version: String,
    pub target_version: String,
    pub attempts: u32,
    pub created_at: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct BootHealth {
    pub klipper_ready: bool,
    pub moonraker_ok: bool,
    pub k2core_ok: bool,
    pub k2ctl_ok: bool,
}

impl BootHealth {
    pub fn is_healthy(&self) -> bool {
        self.klipper_ready && self.moonraker_ok && self.k2core_ok && self.k2ctl_ok
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(tag = "outcome", rename_all = "snake_case")]
pub enum BootVerifyOutcome {
    NoPending,
    Committed {
        slot: Slot,
        version: String,
    },
    RetryLater {
        slot: Slot,
        attempts: u32,
        max_attempts: u32,
    },
    RolledBack {
        from_slot: Slot,
        to_slot: Slot,
        reason: String,
    },
}

pub fn pending_path(state_dir: &Path) -> PathBuf {
    state_dir.join(PENDING_FILENAME)
}

pub async fn load_pending(state_dir: &Path) -> Result<Option<OtaPending>> {
    let path = pending_path(state_dir);
    if !path.exists() {
        return Ok(None);
    }
    let bytes = tokio::fs::read(&path).await?;
    let pending: OtaPending = serde_json::from_slice(&bytes)?;
    Ok(Some(pending))
}

pub async fn save_pending(state_dir: &Path, pending: &OtaPending) -> Result<()> {
    tokio::fs::create_dir_all(state_dir).await?;
    let path = pending_path(state_dir);
    let tmp = path.with_extension("json.tmp");
    let data = serde_json::to_vec_pretty(pending)?;
    tokio::fs::write(&tmp, data).await?;
    tokio::fs::rename(&tmp, &path).await?;
    Ok(())
}

pub async fn clear_pending(state_dir: &Path) -> Result<()> {
    let path = pending_path(state_dir);
    if path.exists() {
        tokio::fs::remove_file(path).await?;
    }
    Ok(())
}

pub async fn manual_rollback(ops: &dyn SystemOps, state_dir: &Path) -> Result<Slot> {
    let snap = ops.safety_snapshot().await?;
    snap.check_safe()?;
    let current = detect_active_slot(ops).await?;
    let target = if let Some(pending) = load_pending(state_dir).await? {
        pending.from_slot
    } else {
        current.other()
    };
    set_boot_slot(ops, target).await?;
    clear_pending(state_dir).await?;
    ops.reboot().await?;
    Ok(target)
}

pub async fn verify_boot(
    ops: &dyn SystemOps,
    state_dir: &Path,
    health: BootHealth,
    reboot_on_rollback: bool,
) -> Result<BootVerifyOutcome> {
    let Some(mut pending) = load_pending(state_dir).await? else {
        return Ok(BootVerifyOutcome::NoPending);
    };

    let active = detect_active_slot(ops).await?;
    if active != pending.to_slot {
        // Already booted back into the previous slot (e.g., after an earlier rollback).
        clear_pending(state_dir).await?;
        return Ok(BootVerifyOutcome::RolledBack {
            from_slot: pending.to_slot,
            to_slot: active,
            reason: format!(
                "expected active slot {} for {}, booted on {}",
                pending.to_slot, pending.target_version, active
            ),
        });
    }

    if health.is_healthy() {
        let _ = ops.fw_setenv("swu_next", "").await;
        clear_pending(state_dir).await?;
        return Ok(BootVerifyOutcome::Committed {
            slot: active,
            version: pending.target_version,
        });
    }

    pending.attempts += 1;
    if pending.attempts < MAX_BOOT_ATTEMPTS {
        save_pending(state_dir, &pending).await?;
        return Ok(BootVerifyOutcome::RetryLater {
            slot: active,
            attempts: pending.attempts,
            max_attempts: MAX_BOOT_ATTEMPTS,
        });
    }

    set_boot_slot(ops, pending.from_slot).await?;
    clear_pending(state_dir).await?;
    if reboot_on_rollback {
        ops.reboot().await?;
    }

    Ok(BootVerifyOutcome::RolledBack {
        from_slot: pending.to_slot,
        to_slot: pending.from_slot,
        reason: format!(
            "unhealthy boot after {} attempts (klipper={}, moonraker={}, k2core={}, k2ctl={})",
            pending.attempts,
            health.klipper_ready,
            health.moonraker_ok,
            health.k2core_ok,
            health.k2ctl_ok
        ),
    })
}
