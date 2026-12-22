use std::fs::{File, OpenOptions};
use std::io::{Read, Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use tokio::process::Command;

use crate::hub::Hub;

#[derive(Debug, Clone)]
pub struct TimelapseConfig {
    pub dir: PathBuf,
    pub work_dir: PathBuf,
    pub fps: u32,
    pub min_free_mb: u64,
    pub max_frames: usize,
    pub keep_raw: bool,
    pub frame_timeout: Duration,
    pub stale_key: Duration,
    pub width: u32,
    pub height: u32,
    pub ffmpeg: String,
}

impl Default for TimelapseConfig {
    fn default() -> Self {
        Self {
            dir: PathBuf::from("/mnt/UDISK/timelapse"),
            work_dir: PathBuf::from("/mnt/UDISK/timelapse/.k2cam"),
            fps: 30,
            min_free_mb: 200,
            max_frames: 20000,
            keep_raw: false,
            frame_timeout: Duration::from_secs(3),
            stale_key: Duration::from_secs(5),
            width: 1280,
            height: 720,
            ffmpeg: "/usr/bin/ffmpeg".into(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct RenderResult {
    pub name: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub file: String,
    pub frames: usize,
    pub bytes: u64,
    pub seconds: f64,
    pub finished: DateTime<Utc>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub error: String,
}

#[derive(Debug, Clone, Serialize, Default)]
pub struct TimelapseStatus {
    pub active: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub started: Option<DateTime<Utc>>,
    pub frames: usize,
    pub missed: usize,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub last_frame: Option<DateTime<Utc>>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub trigger: String,
    pub rendering: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub last_result: Option<RenderResult>,
}

#[derive(Debug, Clone, Serialize, Default)]
pub struct TimelapseProgress {
    pub active: bool,
    pub name: String,
    pub frames: usize,
    pub missed: usize,
    pub started: String,
    pub last_frame: String,
    pub width: u32,
    pub height: u32,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct JobMeta {
    name: String,
    started: DateTime<Utc>,
    frames: usize,
    missed: usize,
    last_frame: Option<DateTime<Utc>>,
    trigger: String,
    #[serde(default)]
    macro_seen: bool,
    offsets: Vec<usize>,
}

pub struct TimelapseManager {
    pub cfg: TimelapseConfig,
    pub hub: Arc<Hub>,
    frame_lock: tokio::sync::Mutex<()>,
    inner: Mutex<Inner>,
}

struct Inner {
    job: Option<JobMeta>,
    last_seq: u64,
    rendering: bool,
    last_result: Option<RenderResult>,
}

impl TimelapseManager {
    pub fn new(cfg: TimelapseConfig, hub: Arc<Hub>) -> Arc<Self> {
        let mut job = None;
        let meta_path = cfg.work_dir.join("meta.json");
        if let Ok(raw) = std::fs::read_to_string(&meta_path) {
            if let Ok(loaded) = serde_json::from_str::<JobMeta>(&raw) {
                job = Some(loaded);
            }
        }
        Arc::new(Self {
            cfg,
            hub,
            frame_lock: tokio::sync::Mutex::new(()),
            inner: Mutex::new(Inner {
                job,
                last_seq: 0,
                rendering: false,
                last_result: None,
            }),
        })
    }

    pub fn dir(&self) -> &Path {
        &self.cfg.dir
    }

    pub fn active(&self) -> (bool, bool) {
        let g = self.inner.lock().unwrap();
        match g.job {
            Some(ref j) => (true, j.macro_seen),
            None => (false, false),
        }
    }

    pub fn status(&self) -> TimelapseStatus {
        let g = self.inner.lock().unwrap();
        let mut st = TimelapseStatus {
            rendering: g.rendering,
            last_result: g.last_result.clone(),
            ..Default::default()
        };
        if let Some(ref j) = g.job {
            st.active = true;
            st.name = j.name.clone();
            st.started = Some(j.started);
            st.frames = j.frames;
            st.missed = j.missed;
            st.last_frame = j.last_frame;
            st.trigger = j.trigger.clone();
        }
        st
    }

    pub fn progress(&self) -> TimelapseProgress {
        let g = self.inner.lock().unwrap();
        match g.job {
            Some(ref j) => TimelapseProgress {
                active: true,
                name: j.name.clone(),
                frames: j.frames,
                missed: j.missed,
                started: j.started.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
                last_frame: j
                    .last_frame
                    .map(|t| t.to_rfc3339_opts(chrono::SecondsFormat::Secs, true))
                    .unwrap_or_default(),
                width: self.cfg.width,
                height: self.cfg.height,
            },
            None => TimelapseProgress {
                width: self.cfg.width,
                height: self.cfg.height,
                ..Default::default()
            },
        }
    }

    pub fn files(&self) -> Vec<serde_json::Value> {
        let Ok(rd) = std::fs::read_dir(&self.cfg.dir) else {
            return Vec::new();
        };
        let mut list = Vec::new();
        for ent in rd.flatten() {
            let name = ent.file_name().to_string_lossy().to_string();
            if name.ends_with(".mp4") && !name.starts_with('.') {
                if let Ok(meta) = ent.metadata() {
                    list.push(serde_json::json!({
                        "name": name,
                        "bytes": meta.len(),
                    }));
                }
            }
        }
        list.sort_by(|a, b| {
            let an = a["name"].as_str().unwrap_or("");
            let bn = b["name"].as_str().unwrap_or("");
            bn.cmp(an)
        });
        list
    }

    pub async fn start(&self, raw_name: &str) -> Result<()> {
        let safe = sanitize_raw_name(raw_name);
        let name = if safe.is_empty() {
            job_name("", Utc::now())
        } else {
            safe
        };

        let _fg = self.frame_lock.lock().await;
        let cur_name = self.inner.lock().unwrap().job.as_ref().map(|j| j.name.clone());
        if let Some(existing) = cur_name {
            if existing == name {
                return Ok(());
            }
            let _ = self.finish_locked().await;
        }

        let mut g = self.inner.lock().unwrap();
        if g.rendering {
            bail!("previous timelapse still rendering");
        }
        std::fs::create_dir_all(&self.cfg.dir)?;
        std::fs::create_dir_all(&self.cfg.work_dir)?;
        let raw_path = self.cfg.work_dir.join("frames.h264");
        let _ = std::fs::remove_file(&raw_path);
        let job = JobMeta {
            name,
            started: Utc::now(),
            frames: 0,
            missed: 0,
            last_frame: None,
            trigger: String::new(),
            macro_seen: false,
            offsets: Vec::new(),
        };
        save_meta(&self.cfg.work_dir, &job)?;
        g.job = Some(job);
        g.last_seq = 0;
        Ok(())
    }

    pub async fn frame(&self, trigger: &str) -> Result<()> {
        let _fg = self.frame_lock.lock().await;

        let (prev_seq, job_frames) = {
            let g = self.inner.lock().unwrap();
            let Some(ref job) = g.job else {
                bail!("no active timelapse");
            };
            if job.frames >= self.cfg.max_frames {
                bail!("max frames ({}) reached", self.cfg.max_frames);
            }
            (g.last_seq, job.frames)
        };

        if let Err(e) = check_free_space(&self.cfg.work_dir, self.cfg.min_free_mb) {
            if let Some(ref mut job) = self.inner.lock().unwrap().job {
                job.missed += 1;
            }
            return Err(e);
        }

        let mut kf_opt = self.hub.last_keyframe();
        let need_wait = match &kf_opt {
            None => true,
            Some(kf) => job_frames > 0 && kf.seq == prev_seq,
        };
        if need_wait {
            let mut kw = self.hub.key_watch();
            let deadline = tokio::time::Instant::now() + self.cfg.frame_timeout;
            loop {
                let rem = deadline.saturating_duration_since(tokio::time::Instant::now());
                if rem.is_zero() {
                    break;
                }
                match tokio::time::timeout(rem, kw.changed()).await {
                    Ok(Ok(())) => {
                        let cand = kw.borrow().clone();
                        if let Some(kf) = cand {
                            if job_frames == 0 || kf.seq != prev_seq {
                                kf_opt = Some(kf);
                                break;
                            }
                            kf_opt = Some(kf);
                        }
                    }
                    _ => break,
                }
            }
        }

        let Some(kf) = kf_opt else {
            if let Some(ref mut job) = self.inner.lock().unwrap().job {
                job.missed += 1;
            }
            bail!("no keyframe available yet");
        };

        if job_frames > 0 && kf.seq == prev_seq {
            let stale_ok = kf.time.elapsed() <= self.cfg.stale_key;
            if !stale_ok {
                if let Some(ref mut job) = self.inner.lock().unwrap().job {
                    job.missed += 1;
                }
                return Ok(());
            }
            // Match Go: if no new keyframe arrives in time and last key is still stale-window
            // fresh, still skip duplicating identical seq so we don't inflate frame count.
            if let Some(ref mut job) = self.inner.lock().unwrap().job {
                job.missed += 1;
            }
            return Ok(());
        }

        let bytes = kf.annex_b();
        let mut g = self.inner.lock().unwrap();
        let Some(ref mut job) = g.job else {
            bail!("no active timelapse");
        };
        if job.frames >= self.cfg.max_frames {
            bail!("max frames ({}) reached", self.cfg.max_frames);
        }
        let raw_path = self.cfg.work_dir.join("frames.h264");
        let mut f = OpenOptions::new().create(true).append(true).open(&raw_path)?;
        let offset = f.metadata()?.len() as usize;
        f.write_all(&bytes)?;
        f.flush()?;

        job.offsets.push(offset);
        job.frames += 1;
        job.last_frame = Some(Utc::now());
        job.trigger = trigger.into();
        if trigger == "macro" {
            job.macro_seen = true;
        }
        save_meta(&self.cfg.work_dir, job)?;
        g.last_seq = kf.seq;
        Ok(())
    }

    pub async fn finish(&self) -> Result<RenderResult> {
        let _fg = self.frame_lock.lock().await;
        self.finish_locked().await
    }

    async fn finish_locked(&self) -> Result<RenderResult> {
        let job = {
            let mut g = self.inner.lock().unwrap();
            let Some(j) = g.job.take() else {
                bail!("no active timelapse");
            };
            g.rendering = true;
            j
        };

        let start = Instant::now();
        let raw_path = self.cfg.work_dir.join("frames.h264");
        let out_name = if job.name.ends_with(".mp4") {
            job.name.clone()
        } else {
            format!("{}.mp4", job.name)
        };
        let out_path = self.cfg.dir.join(&out_name);

        let mut res = RenderResult {
            name: job.name.clone(),
            file: String::new(),
            frames: job.frames,
            bytes: 0,
            seconds: 0.0,
            finished: Utc::now(),
            error: String::new(),
        };

        if job.frames == 0 || !raw_path.exists() {
            res.error = "no frames recorded".into();
        } else if !Path::new(&self.cfg.ffmpeg).exists() {
            res.error = format!("ffmpeg not found at {}", self.cfg.ffmpeg);
        } else {
            let mut cmd = Command::new(&self.cfg.ffmpeg);
            cmd.args([
                "-y",
                "-hide_banner",
                "-loglevel",
                "error",
                "-threads",
                "1",
                "-f",
                "h264",
                "-r",
                &self.cfg.fps.to_string(),
                "-i",
                raw_path.to_string_lossy().as_ref(),
                "-c:v",
                "copy",
                "-movflags",
                "+faststart",
                out_path.to_string_lossy().as_ref(),
            ]);
            let status = match cmd.spawn() {
                Ok(mut child) => {
                    if let Some(pid) = child.id() {
                        low_priority(pid);
                    }
                    child.wait().await
                }
                Err(e) => Err(e),
            };
            match status {
                Ok(s) if s.success() && out_path.exists() => {
                    res.file = out_name;
                    res.bytes = std::fs::metadata(&out_path).map(|m| m.len()).unwrap_or(0);
                }
                Ok(s) => res.error = format!("ffmpeg exited with {s}"),
                Err(e) => res.error = e.to_string(),
            }
        }

        if !self.cfg.keep_raw {
            let _ = std::fs::remove_file(&raw_path);
        }
        let _ = std::fs::remove_file(self.cfg.work_dir.join("meta.json"));

        res.seconds = start.elapsed().as_secs_f64();
        res.finished = Utc::now();

        let mut g = self.inner.lock().unwrap();
        g.rendering = false;
        g.last_result = Some(res.clone());
        Ok(res)
    }

    pub fn cancel(&self) -> Result<()> {
        let mut g = self.inner.lock().unwrap();
        if g.job.take().is_none() {
            bail!("no active timelapse");
        }
        let _ = std::fs::remove_file(self.cfg.work_dir.join("frames.h264"));
        let _ = std::fs::remove_file(self.cfg.work_dir.join("meta.json"));
        Ok(())
    }

    pub fn read_frame_h264(&self, n: usize) -> Option<Vec<u8>> {
        let (start, end) = {
            let g = self.inner.lock().unwrap();
            let job = g.job.as_ref()?;
            let start = *job.offsets.get(n)?;
            let end = job.offsets.get(n + 1).copied();
            (start, end)
        };
        read_slice(&self.cfg.work_dir.join("frames.h264"), start, end)
    }

    pub fn read_latest_frame_h264(&self) -> Option<(usize, Vec<u8>)> {
        let (idx, start) = {
            let g = self.inner.lock().unwrap();
            let job = g.job.as_ref()?;
            let idx = job.offsets.len().checked_sub(1)?;
            (idx, job.offsets[idx])
        };
        let data = read_slice(&self.cfg.work_dir.join("frames.h264"), start, None)?;
        Some((idx, data))
    }
}

fn read_slice(path: &Path, start: usize, end: Option<usize>) -> Option<Vec<u8>> {
    let mut f = File::open(path).ok()?;
    let file_len = f.metadata().ok()?.len() as usize;
    if start >= file_len {
        return None;
    }
    let slice_end = end.unwrap_or(file_len).min(file_len);
    if slice_end <= start {
        return None;
    }
    let len = slice_end - start;
    f.seek(SeekFrom::Start(start as u64)).ok()?;
    let mut buf = vec![0u8; len];
    f.read_exact(&mut buf).ok()?;
    Some(buf)
}

pub fn job_name(print_file: &str, now: DateTime<Utc>) -> String {
    let mut base = Path::new(print_file)
        .file_name()
        .and_then(|x| x.to_str())
        .unwrap_or("");
    for ext in [".gcode", ".3mf", ".bgcode", ".g"] {
        if let Some(stripped) = base.strip_suffix(ext) {
            base = stripped;
            break;
        }
    }
    let mut clean = sanitize_raw_name(base);
    if clean.is_empty() || clean == "." {
        clean = "print".into();
    }
    if clean.len() > 80 {
        clean.truncate(80);
    }
    format!("{}_{}", clean, now.format("%Y%m%d-%H%M%S"))
}

fn sanitize_raw_name(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    let mut prev_us = false;
    for c in s.chars() {
        if c.is_ascii_alphanumeric() || c == '.' || c == '_' || c == '-' {
            out.push(c);
            prev_us = false;
        } else if !prev_us {
            out.push('_');
            prev_us = true;
        }
    }
    out.trim_matches(|c| c == '.' || c == '_').to_string()
}

fn save_meta(dir: &Path, job: &JobMeta) -> Result<()> {
    let tmp = dir.join("meta.json.tmp");
    std::fs::write(&tmp, serde_json::to_vec_pretty(job)?)?;
    std::fs::rename(&tmp, dir.join("meta.json"))?;
    Ok(())
}

#[cfg(target_os = "linux")]
pub fn check_free_space(dir: &Path, min_free_mb: u64) -> Result<()> {
    use std::ffi::CString;
    use std::os::unix::ffi::OsStrExt;

    if min_free_mb == 0 {
        return Ok(());
    }
    let probe = if dir.exists() {
        dir
    } else {
        dir.parent().unwrap_or_else(|| Path::new("/"))
    };
    let c_path = CString::new(probe.as_os_str().as_bytes())?;
    let mut stat: libc::statvfs = unsafe { std::mem::zeroed() };
    let rc = unsafe { libc::statvfs(c_path.as_ptr(), &mut stat) };
    if rc != 0 {
        return Ok(());
    }
    let avail_bytes = (stat.f_bavail as u64).saturating_mul(stat.f_frsize as u64);
    let min_bytes = min_free_mb.saturating_mul(1024 * 1024);
    if avail_bytes < min_bytes {
        bail!(
            "low disk space: {} MB free < {} MB required",
            avail_bytes / (1024 * 1024),
            min_free_mb
        );
    }
    Ok(())
}

#[cfg(not(target_os = "linux"))]
pub fn check_free_space(_dir: &Path, _min_free_mb: u64) -> Result<()> {
    Ok(())
}

#[cfg(target_os = "linux")]
pub fn low_priority(pid: u32) {
    unsafe {
        libc::setpriority(libc::PRIO_PROCESS as _, pid as libc::id_t, 10);
    }
}

#[cfg(not(target_os = "linux"))]
pub fn low_priority(_pid: u32) {}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::TimeZone;

    #[test]
    fn job_name_matches_go_rules() {
        let t = Utc.with_ymd_and_hms(2026, 12, 21, 14, 5, 9).unwrap();
        assert_eq!(
            job_name("/mnt/UDISK/printer_data/gcodes/frame 4x6 PETG.gcode", t),
            "frame_4x6_PETG_20261221-140509"
        );
        assert_eq!(job_name("", t), "print_20261221-140509");
        assert_eq!(job_name("a/b/my.part-1.3mf", t), "my.part-1_20261221-140509");
    }

    #[tokio::test]
    async fn start_frame_seek_latest_and_macro_flag() {
        let hub = Hub::new();
        hub.publish(
            vec![vec![0x67, 0x42, 0x00, 0x1e], vec![0x68, 0xce, 0x38, 0x80], vec![0x65, 0x01]],
            Instant::now(),
        );
        let dir = std::env::temp_dir().join(format!(
            "k2cam_tl_test_{}_{}",
            std::process::id(),
            Utc::now().timestamp_nanos_opt().unwrap_or(0)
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

        assert_eq!(tl.active(), (false, false));
        tl.start("first_job").await.unwrap();
        assert_eq!(tl.active(), (true, false));

        // Same name is idempotent
        tl.start("first_job").await.unwrap();
        tl.frame("layer").await.unwrap();
        assert_eq!(tl.active(), (true, false));

        // Publish a second keyframe and mark macro_seen
        hub.publish(
            vec![vec![0x67, 0x42, 0x00, 0x1e], vec![0x68, 0xce, 0x38, 0x80], vec![0x65, 0x02, 0x03]],
            Instant::now(),
        );
        tl.frame("macro").await.unwrap();
        assert_eq!(tl.active(), (true, true));

        let prog = tl.progress();
        assert!(prog.active);
        assert_eq!(prog.frames, 2);
        assert_eq!(prog.name, "first_job");

        let (idx, latest) = tl.read_latest_frame_h264().unwrap();
        assert_eq!(idx, 1);
        assert!(latest.ends_with(&[0x65, 0x02, 0x03]));
        let f0 = tl.read_frame_h264(0).unwrap();
        assert!(f0.ends_with(&[0x65, 0x01]));
        assert!(tl.read_frame_h264(2).is_none());

        // Starting a different job finishes the old one automatically
        tl.start("second_job").await.unwrap();
        assert_eq!(tl.status().name, "second_job");
        assert_eq!(tl.status().frames, 0);
        assert!(tl.status().last_result.is_some());

        let _ = std::fs::remove_dir_all(&dir);
    }
}
