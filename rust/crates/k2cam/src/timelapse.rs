use std::fs::OpenOptions;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use tokio::process::Command;

use crate::h264::split_annex_b;
use crate::hub::Hub;

#[derive(Debug, Clone)]
pub struct TimelapseConfig {
    pub dir: PathBuf,
    pub work_dir: PathBuf,
    pub fps: u32,
    pub min_free_mb: u64,
    pub max_frames: usize,
    pub keep_raw: bool,
    pub ffmpeg: String,
}

impl Default for TimelapseConfig {
    fn default() -> Self {
        Self {
            dir: PathBuf::from("/mnt/UDISK/printer_data/timelapse"),
            work_dir: PathBuf::from("/mnt/UDISK/printer_data/timelapse/.k2cam"),
            fps: 30,
            min_free_mb: 200,
            max_frames: 20000,
            keep_raw: false,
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

#[derive(Debug, Clone, Serialize, Deserialize)]
struct JobMeta {
    name: String,
    started: DateTime<Utc>,
    frames: usize,
    missed: usize,
    last_frame: Option<DateTime<Utc>>,
    trigger: String,
    offsets: Vec<usize>,
}

pub struct TimelapseManager {
    pub cfg: TimelapseConfig,
    pub hub: Arc<Hub>,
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
        list
    }

    pub fn start(&self, raw_name: &str) -> Result<()> {
        let mut g = self.inner.lock().unwrap();
        if g.job.is_some() {
            bail!("timelapse already active");
        }
        if g.rendering {
            bail!("previous timelapse still rendering");
        }
        std::fs::create_dir_all(&self.cfg.dir)?;
        std::fs::create_dir_all(&self.cfg.work_dir)?;
        let safe = sanitize_name(raw_name);
        let raw_path = self.cfg.work_dir.join("frames.h264");
        let _ = std::fs::remove_file(&raw_path);
        let job = JobMeta {
            name: safe,
            started: Utc::now(),
            frames: 0,
            missed: 0,
            last_frame: None,
            trigger: String::new(),
            offsets: Vec::new(),
        };
        save_meta(&self.cfg.work_dir, &job)?;
        g.job = Some(job);
        g.last_seq = 0;
        Ok(())
    }

    pub async fn frame(&self, trigger: &str) -> Result<()> {
        let Some(kf) = self.hub.last_keyframe() else {
            self.inner.lock().unwrap().job.as_mut().map(|j| j.missed += 1);
            bail!("no keyframe available yet");
        };
        let bytes = kf.annex_b();

        let mut g = self.inner.lock().unwrap();
        let prev_seq = g.last_seq;
        let max_frames = self.cfg.max_frames;
        let Some(ref mut job) = g.job else {
            bail!("no active timelapse");
        };
        if job.frames >= max_frames {
            bail!("max frames ({max_frames}) reached");
        }
        if kf.seq == prev_seq && job.frames > 0 {
            job.missed += 1;
            return Ok(());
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
        save_meta(&self.cfg.work_dir, job)?;
        g.last_seq = kf.seq;
        Ok(())
    }

    pub async fn finish(&self) -> Result<RenderResult> {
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
        let out_name = format!(
            "{}-{}.mp4",
            job.name,
            Utc::now().format("%Y%m%d-%H%M%S")
        );
        let out_path = self.cfg.dir.join(&out_name);

        let mut res = RenderResult {
            name: out_name.clone(),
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
            let status = Command::new(&self.cfg.ffmpeg)
                .args([
                    "-y",
                    "-hide_banner",
                    "-loglevel",
                    "error",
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
                ])
                .status()
                .await;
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
        let g = self.inner.lock().unwrap();
        let job = g.job.as_ref()?;
        let start = *job.offsets.get(n)?;
        let end = job.offsets.get(n + 1).copied();
        let raw = std::fs::read(self.cfg.work_dir.join("frames.h264")).ok()?;
        let slice = match end {
            Some(e) if e <= raw.len() => &raw[start..e],
            _ => &raw[start..],
        };
        let _ = split_annex_b(slice);
        Some(slice.to_vec())
    }
}

fn sanitize_name(s: &str) -> String {
    let base = Path::new(s)
        .file_stem()
        .and_then(|x| x.to_str())
        .unwrap_or("print");
    let clean: String = base
        .chars()
        .map(|c| if c.is_ascii_alphanumeric() || c == '-' || c == '_' { c } else { '_' })
        .collect();
    if clean.is_empty() {
        "print".into()
    } else {
        clean
    }
}

fn save_meta(dir: &Path, job: &JobMeta) -> Result<()> {
    let tmp = dir.join("meta.json.tmp");
    std::fs::write(&tmp, serde_json::to_vec_pretty(job)?)?;
    std::fs::rename(&tmp, dir.join("meta.json"))?;
    Ok(())
}

#[allow(dead_code)]
fn _keep_dur(_: Duration) {}
