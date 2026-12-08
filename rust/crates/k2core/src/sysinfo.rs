use std::path::{Path, PathBuf};
use std::process::Command;

use anyhow::{bail, Result};
use chrono::{DateTime, Utc};
use serde::Serialize;

use crate::config::Config;

#[derive(Debug, Clone, Serialize)]
pub struct DiskUsage {
    pub path: String,
    pub total_mb: u64,
    pub free_mb: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ShortInfo {
    pub hostname: String,
    pub version: String,
    pub mcu_version: String,
    pub disk: DiskUsage,
    pub uptime_s: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct SystemInfo {
    pub hostname: String,
    pub arch: String,
    pub kernel: String,
    pub firmware_version: String,
    pub klipper_version: String,
    pub moonraker_version: String,
    pub mcu_version: String,
    pub disk: DiskUsage,
    pub uptime_s: u64,
}

pub struct SysManager {
    pub cfg: Config,
    pub started: std::time::Instant,
}

impl SysManager {
    pub fn new(cfg: Config) -> Self {
        Self {
            cfg,
            started: std::time::Instant::now(),
        }
    }

    pub fn short(&self) -> ShortInfo {
        ShortInfo {
            hostname: hostname(),
            version: env!("CARGO_PKG_VERSION").into(),
            mcu_version: read_trimmed(&self.cfg.paths.mcu_version),
            disk: disk_usage(&self.cfg.paths.gcodes),
            uptime_s: system_uptime_s().unwrap_or_else(|| self.started.elapsed().as_secs()),
        }
    }

    pub fn info(&self) -> SystemInfo {
        SystemInfo {
            hostname: hostname(),
            arch: std::env::consts::ARCH.into(),
            kernel: read_trimmed("/proc/sys/kernel/osrelease"),
            firmware_version: read_trimmed("/etc/openk2/version"),
            klipper_version: String::new(),
            moonraker_version: String::new(),
            mcu_version: read_trimmed(&self.cfg.paths.mcu_version),
            disk: disk_usage(&self.cfg.paths.gcodes),
            uptime_s: system_uptime_s().unwrap_or_else(|| self.started.elapsed().as_secs()),
        }
    }

    pub fn collect_logs(&self, now: DateTime<Utc>) -> Result<(String, u64)> {
        std::fs::create_dir_all(&self.cfg.paths.log_dir)?;
        let ts = now.format("%Y%m%d-%H%M%S");
        let archive = Path::new(&self.cfg.paths.log_dir).join(format!("k2core-logs-{ts}.tar.gz"));

        let mut sources = Vec::new();
        for p in [
            self.cfg.log.file.as_str(),
            &format!("{}/klippy.log", self.cfg.paths.printer_logs),
            &format!("{}/moonraker.log", self.cfg.paths.printer_logs),
        ] {
            if Path::new(p).exists() {
                sources.push(p.to_string());
            }
        }
        if sources.is_empty() {
            bail!("no log files found to collect");
        }

        let status = Command::new("tar")
            .arg("-czf")
            .arg(&archive)
            .args(&sources)
            .status()?;
        if !status.success() {
            bail!("tar failed with status {status}");
        }
        self.prune_archives();
        let meta = std::fs::metadata(&archive)?;
        Ok((archive.to_string_lossy().to_string(), meta.len()))
    }

    fn prune_archives(&self) {
        let keep = self.cfg.system.log_archives_keep.max(1);
        let Ok(entries) = std::fs::read_dir(&self.cfg.paths.log_dir) else {
            return;
        };
        let mut archives: Vec<PathBuf> = entries
            .flatten()
            .map(|e| e.path())
            .filter(|p| {
                p.file_name()
                    .and_then(|n| n.to_str())
                    .map(|n| n.starts_with("k2core-logs-") && n.ends_with(".tar.gz"))
                    .unwrap_or(false)
            })
            .collect();
        archives.sort();
        while archives.len() > keep {
            let old = archives.remove(0);
            let _ = std::fs::remove_file(old);
        }
    }

    pub fn check_update_path(&self, raw: &str) -> Result<String> {
        let p = Path::new(raw);
        if !p.is_absolute() || !raw.ends_with(".img") {
            bail!("path must be an absolute .img file");
        }
        let canon_dir_ok = self.cfg.system.update_dirs.iter().any(|d| {
            let clean = d.trim_end_matches('/');
            raw.starts_with(&format!("{clean}/"))
        });
        if !canon_dir_ok {
            bail!(
                "update images must be under {}",
                self.cfg.system.update_dirs.join(" or ")
            );
        }
        if !p.is_file() {
            bail!("{raw} is not a file");
        }
        Ok(raw.to_string())
    }

    pub fn start_update(&self, path: &str) -> Result<()> {
        let script = &self.cfg.system.update_script;
        if !Path::new(script).exists() {
            bail!("update script missing: {script}");
        }
        Command::new(script).arg(path).spawn()?;
        Ok(())
    }

    pub fn reboot(&self) {
        tokio::spawn(async {
            tokio::time::sleep(std::time::Duration::from_secs(2)).await;
            let _ = Command::new("reboot").status();
        });
    }
}

fn read_trimmed(path: &str) -> String {
    std::fs::read_to_string(path)
        .map(|s| s.trim().to_string())
        .unwrap_or_default()
}

pub fn hostname() -> String {
    if let Ok(h) = std::fs::read_to_string("/proc/sys/kernel/hostname") {
        let trimmed = h.trim();
        if !trimmed.is_empty() {
            return trimmed.to_string();
        }
    }
    "k2".into()
}

fn system_uptime_s() -> Option<u64> {
    let raw = std::fs::read_to_string("/proc/uptime").ok()?;
    let first = raw.split_whitespace().next()?;
    first.parse::<f64>().ok().map(|v| v as u64)
}

#[cfg(unix)]
pub fn disk_usage(path: &str) -> DiskUsage {
    use std::ffi::CString;
    let Ok(cpath) = CString::new(path) else {
        return DiskUsage {
            path: path.into(),
            total_mb: 0,
            free_mb: 0,
        };
    };
    unsafe {
        let mut st: libc::statvfs = std::mem::zeroed();
        if libc::statvfs(cpath.as_ptr(), &mut st) == 0 {
            let bsize = if st.f_frsize > 0 {
                st.f_frsize as u64
            } else {
                st.f_bsize as u64
            };
            let total_mb = (st.f_blocks as u64).saturating_mul(bsize) >> 20;
            let free_mb = (st.f_bavail as u64).saturating_mul(bsize) >> 20;
            return DiskUsage {
                path: path.into(),
                total_mb,
                free_mb,
            };
        }
    }
    DiskUsage {
        path: path.into(),
        total_mb: 0,
        free_mb: 0,
    }
}

#[cfg(not(unix))]
pub fn disk_usage(path: &str) -> DiskUsage {
    DiskUsage {
        path: path.into(),
        total_mb: 0,
        free_mb: 0,
    }
}
