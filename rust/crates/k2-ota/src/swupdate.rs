use std::future::Future;
use std::path::Path;
use std::pin::Pin;
use std::process::Command;

use chrono::Utc;
use serde::{Deserialize, Serialize};

use crate::rollback::{save_pending, OtaPending};
use crate::{OtaError, Result};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Slot {
    A,
    B,
}

impl Slot {
    pub fn other(self) -> Self {
        match self {
            Slot::A => Slot::B,
            Slot::B => Slot::A,
        }
    }

    pub fn boot_partition(self) -> &'static str {
        match self {
            Slot::A => "bootA",
            Slot::B => "bootB",
        }
    }

    pub fn root_partition(self) -> &'static str {
        match self {
            Slot::A => "rootfsA",
            Slot::B => "rootfsB",
        }
    }

    pub fn swupdate_selection(self) -> &'static str {
        match self {
            Slot::A => "stable,now_A_next_B",
            Slot::B => "stable,now_B_next_A",
        }
    }
}

impl std::fmt::Display for Slot {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Slot::A => write!(f, "A"),
            Slot::B => write!(f, "B"),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct OtaSafetySnapshot {
    pub printer_state: String,
    pub extruder_target: f64,
    pub bed_target: f64,
    pub chamber_target: f64,
}

impl OtaSafetySnapshot {
    pub fn check_safe(&self) -> Result<()> {
        let st = self.printer_state.trim().to_ascii_lowercase();
        if st == "printing" || st == "paused" {
            return Err(OtaError::UnsafeState(format!(
                "refusing OTA while printer state is '{st}'"
            )));
        }
        if self.extruder_target > 0.0 || self.bed_target > 0.0 || self.chamber_target > 0.0 {
            return Err(OtaError::UnsafeState(format!(
                "refusing OTA while heaters are active (extruder={}, bed={}, chamber={})",
                self.extruder_target, self.bed_target, self.chamber_target
            )));
        }
        Ok(())
    }
}

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;

pub trait SystemOps: Send + Sync {
    fn fw_printenv<'a>(&'a self, key: &'a str) -> BoxFuture<'a, Result<String>>;
    fn fw_setenv<'a>(&'a self, key: &'a str, val: &'a str) -> BoxFuture<'a, Result<()>>;
    fn swupdate_check<'a>(
        &'a self,
        img_path: &'a Path,
        selection: &'a str,
    ) -> BoxFuture<'a, Result<()>>;
    fn swupdate_apply<'a>(
        &'a self,
        img_path: &'a Path,
        selection: &'a str,
    ) -> BoxFuture<'a, Result<()>>;
    fn safety_snapshot<'a>(&'a self) -> BoxFuture<'a, Result<OtaSafetySnapshot>>;
    fn reboot<'a>(&'a self) -> BoxFuture<'a, Result<()>>;
}

pub struct LiveSystemOps {
    pub moonraker_url: String,
    pub http: reqwest::Client,
}

impl LiveSystemOps {
    pub fn new(moonraker_url: impl Into<String>) -> Self {
        Self {
            moonraker_url: moonraker_url.into(),
            http: reqwest::Client::builder()
                .timeout(std::time::Duration::from_secs(5))
                .build()
                .unwrap_or_default(),
        }
    }
}

impl SystemOps for LiveSystemOps {
    fn fw_printenv<'a>(&'a self, key: &'a str) -> BoxFuture<'a, Result<String>> {
        Box::pin(async move {
            let key = key.to_string();
            tokio::task::spawn_blocking(move || {
                let out = Command::new("fw_printenv").args(["-n", &key]).output()?;
                if !out.status.success() {
                    return Err(OtaError::CommandFailed(format!(
                        "fw_printenv {key} failed: {}",
                        String::from_utf8_lossy(&out.stderr).trim()
                    )));
                }
                Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
            })
            .await
            .map_err(|e| OtaError::CommandFailed(e.to_string()))?
        })
    }

    fn fw_setenv<'a>(&'a self, key: &'a str, val: &'a str) -> BoxFuture<'a, Result<()>> {
        Box::pin(async move {
            let key = key.to_string();
            let val = val.to_string();
            tokio::task::spawn_blocking(move || {
                let out = Command::new("fw_setenv").args([&key, &val]).output()?;
                if !out.status.success() {
                    return Err(OtaError::CommandFailed(format!(
                        "fw_setenv {key} {val} failed: {}",
                        String::from_utf8_lossy(&out.stderr).trim()
                    )));
                }
                Ok(())
            })
            .await
            .map_err(|e| OtaError::CommandFailed(e.to_string()))?
        })
    }

    fn swupdate_check<'a>(
        &'a self,
        img_path: &'a Path,
        selection: &'a str,
    ) -> BoxFuture<'a, Result<()>> {
        Box::pin(async move {
            let path = img_path.to_path_buf();
            let sel = selection.to_string();
            tokio::task::spawn_blocking(move || {
                let out = Command::new("swupdate")
                    .arg("-c")
                    .arg("-i")
                    .arg(&path)
                    .arg("-e")
                    .arg(&sel)
                    .output()?;
                if !out.status.success() {
                    return Err(OtaError::CommandFailed(format!(
                        "swupdate pre-check failed: {}",
                        String::from_utf8_lossy(&out.stderr).trim()
                    )));
                }
                Ok(())
            })
            .await
            .map_err(|e| OtaError::CommandFailed(e.to_string()))?
        })
    }

    fn swupdate_apply<'a>(
        &'a self,
        img_path: &'a Path,
        selection: &'a str,
    ) -> BoxFuture<'a, Result<()>> {
        Box::pin(async move {
            let path = img_path.to_path_buf();
            let sel = selection.to_string();
            tokio::task::spawn_blocking(move || {
                let out = Command::new("swupdate")
                    .arg("-v")
                    .arg("-i")
                    .arg(&path)
                    .arg("-e")
                    .arg(&sel)
                    .output()?;
                if !out.status.success() {
                    let stdout = String::from_utf8_lossy(&out.stdout);
                    let stderr = String::from_utf8_lossy(&out.stderr);
                    return Err(OtaError::CommandFailed(format!(
                        "swupdate apply failed: {} {}",
                        stderr.trim(),
                        stdout.trim()
                    )));
                }
                Ok(())
            })
            .await
            .map_err(|e| OtaError::CommandFailed(e.to_string()))?
        })
    }

    fn safety_snapshot<'a>(&'a self) -> BoxFuture<'a, Result<OtaSafetySnapshot>> {
        Box::pin(async move {
            let url = format!(
                "{}/printer/objects/query?print_stats&extruder&heater_bed&heater_generic%20chamber_heater",
                self.moonraker_url.trim_end_matches('/')
            );
            let val: serde_json::Value = self
                .http
                .get(&url)
                .send()
                .await
                .map_err(|e| {
                    OtaError::UnsafeState(format!("cannot reach moonraker for safety check: {e}"))
                })?
                .error_for_status()
                .map_err(|e| {
                    OtaError::UnsafeState(format!("moonraker returned error on safety check: {e}"))
                })?
                .json()
                .await?;

            let status = &val["result"]["status"];
            let printer_state = status["print_stats"]["state"]
                .as_str()
                .unwrap_or("unknown")
                .to_string();
            let extruder_target = status["extruder"]["target"].as_f64().unwrap_or(0.0);
            let bed_target = status["heater_bed"]["target"].as_f64().unwrap_or(0.0);
            let chamber_target = status["heater_generic chamber_heater"]["target"]
                .as_f64()
                .unwrap_or(0.0);

            Ok(OtaSafetySnapshot {
                printer_state,
                extruder_target,
                bed_target,
                chamber_target,
            })
        })
    }

    fn reboot<'a>(&'a self) -> BoxFuture<'a, Result<()>> {
        Box::pin(async move {
            tokio::task::spawn_blocking(move || {
                let out = Command::new("reboot").output()?;
                if !out.status.success() {
                    return Err(OtaError::CommandFailed(format!(
                        "reboot failed: {}",
                        String::from_utf8_lossy(&out.stderr).trim()
                    )));
                }
                Ok(())
            })
            .await
            .map_err(|e| OtaError::CommandFailed(e.to_string()))?
        })
    }
}

pub async fn detect_active_slot(ops: &dyn SystemOps) -> Result<Slot> {
    let boot = ops.fw_printenv("boot_partition").await?;
    let root = ops.fw_printenv("root_partition").await?;
    match (boot.trim(), root.trim()) {
        ("bootA", "rootfsA") => Ok(Slot::A),
        ("bootB", "rootfsB") => Ok(Slot::B),
        _ => Err(OtaError::CommandFailed(format!(
            "ambiguous partition env: boot_partition={boot}, root_partition={root}"
        ))),
    }
}

pub async fn set_boot_slot(ops: &dyn SystemOps, slot: Slot) -> Result<()> {
    ops.fw_setenv("boot_partition", slot.boot_partition()).await?;
    ops.fw_setenv("root_partition", slot.root_partition()).await?;
    Ok(())
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ApplyReport {
    pub from_slot: Slot,
    pub to_slot: Slot,
    pub selection: String,
    pub target_version: String,
    pub rebooted: bool,
}

pub async fn apply_image(
    ops: &dyn SystemOps,
    img_path: &Path,
    previous_version: &str,
    target_version: &str,
    state_dir: &Path,
    reboot_after: bool,
) -> Result<ApplyReport> {
    if !img_path.exists() {
        return Err(OtaError::Io(std::io::Error::new(
            std::io::ErrorKind::NotFound,
            format!("OTA image not found: {}", img_path.display()),
        )));
    }

    // 1. Refuse if printing, paused, or any heater is active.
    let snap = ops.safety_snapshot().await?;
    snap.check_safe()?;

    // 2. Detect current slot and compute SWUpdate selection.
    let from_slot = detect_active_slot(ops).await?;
    let to_slot = from_slot.other();
    let selection = from_slot.swupdate_selection();

    // 3. Dry-run image verification via swupdate -c -i ... -e <selection>.
    ops.swupdate_check(img_path, selection).await?;

    // 4. Write the image to the inactive slot via swupdate.
    ops.swupdate_apply(img_path, selection).await?;

    // 5. Record pending verification state before reboot so boot verification can roll back on failure.
    let pending = OtaPending {
        from_slot,
        to_slot,
        previous_version: previous_version.to_string(),
        target_version: target_version.to_string(),
        attempts: 0,
        created_at: Utc::now().to_rfc3339(),
    };
    save_pending(state_dir, &pending).await?;

    if reboot_after {
        ops.reboot().await?;
    }

    Ok(ApplyReport {
        from_slot,
        to_slot,
        selection: selection.to_string(),
        target_version: target_version.to_string(),
        rebooted: reboot_after,
    })
}
