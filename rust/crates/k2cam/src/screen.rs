use std::collections::HashMap;
use std::path::Path;
use std::process::Stdio;
use std::sync::atomic::{AtomicBool, AtomicU64, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use bytes::Bytes;
use chrono::{DateTime, Utc};
use serde::Serialize;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::process::Command;
use tokio::sync::{broadcast, mpsc, watch};

use crate::hub::Hub;

pub const SCREEN_MAGIC: &[u8; 4] = b"K2SF";
const CLK_TCK: f64 = 100.0;
const WATCH_EVERY: Duration = Duration::from_secs(2);

#[derive(Debug, Clone)]
pub struct ScreenConfig {
    pub ffmpeg: String,
    pub smooth_cap: f64,
    pub linger: Duration,
    pub max_decoders: usize,
    pub max_w: u16,
    pub max_h: u16,
}

impl Default for ScreenConfig {
    fn default() -> Self {
        Self {
            ffmpeg: "/usr/bin/ffmpeg".into(),
            smooth_cap: 85.0,
            linger: Duration::from_secs(5),
            max_decoders: 2,
            max_w: 1280,
            max_h: 720,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
struct DecoderKey {
    w: u16,
    h: u16,
    mode: String,
}

#[derive(Debug, Clone)]
pub struct ScreenFrame {
    pub w: u16,
    pub h: u16,
    pub pix: Bytes,
    pub seq: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct DecoderInfo {
    pub w: u16,
    pub h: u16,
    pub requested_mode: String,
    pub mode: String,
    pub clients: usize,
    pub frames: u64,
    pub cpu_percent: f64,
    pub started: DateTime<Utc>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub note: String,
}

pub struct ScreenFeed {
    cfg: ScreenConfig,
    hub: Arc<Hub>,
    decs: Mutex<HashMap<DecoderKey, Arc<Decoder>>>,
}

struct Decoder {
    key: DecoderKey,
    smooth_cap: f64,
    started: DateTime<Utc>,
    refs: AtomicUsize,
    last_use: Mutex<Instant>,
    key_only: AtomicBool,
    stopped: AtomicBool,
    frames: AtomicU64,
    cpu_percent: Mutex<f64>,
    note: Mutex<String>,
    err: Mutex<Option<String>>,
    frame_tx: watch::Sender<Option<Arc<ScreenFrame>>>,
    stop_tx: watch::Sender<bool>,
}

pub struct DecoderLease {
    feed: Arc<ScreenFeed>,
    dec: Arc<Decoder>,
}

impl DecoderLease {
    pub async fn next_frame(&self, after_seq: u64, timeout: Duration) -> Result<Arc<ScreenFrame>> {
        let mut rx = self.dec.frame_tx.subscribe();
        let deadline = tokio::time::Instant::now() + timeout;
        loop {
            if let Some(fr) = rx.borrow().clone() {
                if fr.seq > after_seq {
                    return Ok(fr);
                }
            }
            if let Some(ref e) = *self.dec.err.lock().unwrap() {
                bail!("decoder stopped: {e}");
            }
            if self.dec.stopped.load(Ordering::Relaxed) {
                bail!("decoder stopped");
            }
            let rem = deadline.saturating_duration_since(tokio::time::Instant::now());
            if rem.is_zero() {
                bail!("screen frame timeout");
            }
            match tokio::time::timeout(rem, rx.changed()).await {
                Ok(Ok(())) => {}
                Ok(Err(_)) => bail!("decoder closed"),
                Err(_) => bail!("screen frame timeout"),
            }
        }
    }
}

impl Drop for DecoderLease {
    fn drop(&mut self) {
        let prev = self.dec.refs.fetch_sub(1, Ordering::AcqRel);
        *self.dec.last_use.lock().unwrap() = Instant::now();
        if prev <= 1 {
            let feed = Arc::clone(&self.feed);
            let dec = Arc::clone(&self.dec);
            let linger = feed.cfg.linger;
            tokio::spawn(async move {
                tokio::time::sleep(linger).await;
                let mut map = feed.decs.lock().unwrap();
                let idle = dec.refs.load(Ordering::Acquire) == 0
                    && dec.last_use.lock().unwrap().elapsed() >= linger;
                if idle {
                    if let Some(cur) = map.get(&dec.key) {
                        if Arc::ptr_eq(cur, &dec) {
                            dec.stop("no clients");
                            map.remove(&dec.key);
                        }
                    }
                }
            });
        }
    }
}

impl ScreenFeed {
    pub fn new(ffmpeg: impl Into<String>, hub: Arc<Hub>) -> Self {
        Self::with_config(
            ScreenConfig {
                ffmpeg: ffmpeg.into(),
                ..Default::default()
            },
            hub,
        )
    }

    pub fn with_config(cfg: ScreenConfig, hub: Arc<Hub>) -> Self {
        Self {
            cfg,
            hub,
            decs: Mutex::new(HashMap::new()),
        }
    }

    pub fn validate(&self, w: u16, h: u16, mode: &str) -> Result<(u16, u16, String)> {
        let (w, h) = if w == 0 && h == 0 { (440, 330) } else { (w, h) };
        if w < 16 || h < 16 || w > self.cfg.max_w || h > self.cfg.max_h {
            bail!("size must be 16x16 to {}x{}", self.cfg.max_w, self.cfg.max_h);
        }
        if (w % 2) != 0 || (h % 2) != 0 {
            bail!("dimensions must be even");
        }
        let m = match mode {
            "" | "key" | "auto" => "key",
            "smooth" | "full" => "smooth",
            _ => bail!("mode must be key or smooth"),
        };
        Ok((w, h, m.to_string()))
    }

    pub fn acquire(self: &Arc<Self>, w: u16, h: u16, mode: &str) -> Result<DecoderLease> {
        if self.cfg.ffmpeg.is_empty() || !Path::new(&self.cfg.ffmpeg).exists() {
            bail!("no ffmpeg for the screen feed");
        }
        let key = DecoderKey {
            w,
            h,
            mode: mode.to_string(),
        };
        let mut map = self.decs.lock().unwrap();
        if let Some(existing) = map.get(&key) {
            if !existing.stopped.load(Ordering::Relaxed) && existing.err.lock().unwrap().is_none() {
                existing.refs.fetch_add(1, Ordering::AcqRel);
                *existing.last_use.lock().unwrap() = Instant::now();
                return Ok(DecoderLease {
                    feed: Arc::clone(self),
                    dec: Arc::clone(existing),
                });
            }
            existing.stop("restarting");
            map.remove(&key);
        }

        if map.len() >= self.cfg.max_decoders {
            let idle_key = map
                .iter()
                .find(|(_, d)| d.refs.load(Ordering::Acquire) == 0)
                .map(|(k, _)| k.clone());
            if let Some(k) = idle_key {
                if let Some(old) = map.remove(&k) {
                    old.stop("replaced");
                }
            } else {
                bail!("screen feed busy with other sizes");
            }
        }

        let dec = self.start_decoder(key.clone())?;
        dec.refs.fetch_add(1, Ordering::AcqRel);
        map.insert(key, Arc::clone(&dec));
        Ok(DecoderLease {
            feed: Arc::clone(self),
            dec,
        })
    }

    fn start_decoder(&self, key: DecoderKey) -> Result<Arc<Decoder>> {
        let vf = format!(
            "scale={}:{}:force_original_aspect_ratio=decrease:flags=fast_bilinear,pad={}:{}:(ow-iw)/2:(oh-ih)/2:black",
            key.w, key.h, key.w, key.h
        );
        let mut child = Command::new(&self.cfg.ffmpeg)
            .args([
                "-hide_banner",
                "-loglevel",
                "error",
                "-threads",
                "1",
                "-skip_loop_filter",
                "all",
                "-flags2",
                "+fast",
                "-probesize",
                "32",
                "-analyzeduration",
                "0",
                "-f",
                "h264",
                "-i",
                "pipe:0",
                "-vf",
                &vf,
                "-pix_fmt",
                "bgra",
                "-vsync",
                "0",
                "-f",
                "rawvideo",
                "pipe:1",
            ])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .kill_on_drop(true)
            .spawn()?;

        let pid = child.id();
        if let Some(p) = pid {
            low_priority(p);
        }

        let stdin = child.stdin.take().unwrap();
        let stdout = child.stdout.take().unwrap();
        let (frame_tx, _) = watch::channel(None);
        let (stop_tx, stop_rx) = watch::channel(false);

        let dec = Arc::new(Decoder {
            key: key.clone(),
            smooth_cap: self.cfg.smooth_cap,
            started: Utc::now(),
            refs: AtomicUsize::new(0),
            last_use: Mutex::new(Instant::now()),
            key_only: AtomicBool::new(key.mode == "key"),
            stopped: AtomicBool::new(false),
            frames: AtomicU64::new(0),
            cpu_percent: Mutex::new(-1.0),
            note: Mutex::new(String::new()),
            err: Mutex::new(None),
            frame_tx,
            stop_tx,
        });

        tracing::info!("screen: decoder {}x{} ({}) started", key.w, key.h, key.mode);

        // Feed task
        let hub = Arc::clone(&self.hub);
        let dec_f = Arc::clone(&dec);
        let mut stop_f = stop_rx.clone();
        let feeder = tokio::spawn(async move {
            let mut stdin = stdin;
            let mut sub = hub.subscribe();
            let mut sent_key = false;
            if let Some(kf) = hub.last_keyframe() {
                if stdin.write_all(&kf.annex_b()).await.is_err() {
                    return;
                }
                sent_key = true;
            }
            loop {
                tokio::select! {
                    _ = stop_f.changed() => {
                        if *stop_f.borrow() {
                            break;
                        }
                    }
                    item = sub.recv() => {
                        match item {
                            Ok(f) => {
                                if dec_f.key_only.load(Ordering::Relaxed) && !f.key {
                                    continue;
                                }
                                if !sent_key {
                                    if !f.key {
                                        continue;
                                    }
                                    sent_key = true;
                                }
                                if stdin.write_all(&f.annex_b()).await.is_err() {
                                    break;
                                }
                            }
                            Err(broadcast::error::RecvError::Lagged(_)) => {
                                sent_key = false;
                            }
                            Err(broadcast::error::RecvError::Closed) => break,
                        }
                    }
                }
            }
        });

        // Reader task (owns child so kill_on_drop cleans up on stop)
        let dec_r = Arc::clone(&dec);
        let mut stop_r = stop_rx.clone();
        let w = key.w;
        let h = key.h;
        tokio::spawn(async move {
            let mut stdout = stdout;
            let mut child = child;
            let frame_len = (w as usize) * (h as usize) * 4;
            let mut buf = vec![0u8; frame_len];
            loop {
                tokio::select! {
                    _ = stop_r.changed() => {
                        if *stop_r.borrow() {
                            break;
                        }
                    }
                    res = stdout.read_exact(&mut buf) => {
                        match res {
                            Ok(_) => {
                                let seq = dec_r.frames.fetch_add(1, Ordering::Relaxed) + 1;
                                let fr = Arc::new(ScreenFrame {
                                    w,
                                    h,
                                    pix: Bytes::copy_from_slice(&buf),
                                    seq,
                                });
                                let _ = dec_r.frame_tx.send(Some(fr));
                            }
                            Err(e) => {
                                if !dec_r.stopped.load(Ordering::Relaxed) {
                                    *dec_r.err.lock().unwrap() = Some(e.to_string());
                                }
                                break;
                            }
                        }
                    }
                }
            }
            feeder.abort();
            dec_r.stopped.store(true, Ordering::Relaxed);
            let _ = dec_r.stop_tx.send(true);
            let _ = child.kill().await;
            let _ = child.wait().await;
        });

        // CPU watch task
        if let Some(p) = pid {
            let dec_w = Arc::clone(&dec);
            let mut stop_w = stop_rx;
            tokio::spawn(async move {
                let mut prev = read_cpu_ticks(p);
                let mut prev_at = Instant::now();
                let mut ticker = tokio::time::interval(WATCH_EVERY);
                ticker.tick().await;
                loop {
                    tokio::select! {
                        _ = stop_w.changed() => {
                            if *stop_w.borrow() {
                                break;
                            }
                        }
                        _ = ticker.tick() => {
                            if dec_w.stopped.load(Ordering::Relaxed) {
                                break;
                            }
                            let cur = read_cpu_ticks(p);
                            let now = Instant::now();
                            if let (Some(p0), Some(p1)) = (prev, cur) {
                                let dt = now.duration_since(prev_at).as_secs_f64();
                                if dt > 0.0 && p1 >= p0 {
                                    let cpu_s = (p1 - p0) as f64 / CLK_TCK;
                                    let pct = 100.0 * cpu_s / dt;
                                    *dec_w.cpu_percent.lock().unwrap() = pct;
                                    if dec_w.key.mode == "smooth"
                                        && !dec_w.key_only.load(Ordering::Relaxed)
                                        && pct > dec_w.smooth_cap
                                    {
                                        dec_w.key_only.store(true, Ordering::Relaxed);
                                        let msg = format!(
                                            "smooth mode used {pct:.0}% of a core (cap {:.0}%): keyframes only, 1 fps",
                                            dec_w.smooth_cap
                                        );
                                        tracing::warn!("screen: {msg}");
                                        *dec_w.note.lock().unwrap() = msg;
                                    }
                                }
                            }
                            prev = cur;
                            prev_at = now;
                        }
                    }
                }
            });
        }

        Ok(dec)
    }

    pub fn decoders(&self) -> Vec<DecoderInfo> {
        let map = self.decs.lock().unwrap();
        map.values()
            .map(|d| DecoderInfo {
                w: d.key.w,
                h: d.key.h,
                requested_mode: d.key.mode.clone(),
                mode: if d.key_only.load(Ordering::Relaxed) {
                    "key".into()
                } else {
                    "smooth".into()
                },
                clients: d.refs.load(Ordering::Acquire),
                frames: d.frames.load(Ordering::Relaxed),
                cpu_percent: *d.cpu_percent.lock().unwrap(),
                started: d.started,
                note: d.note.lock().unwrap().clone(),
            })
            .collect()
    }

    pub fn close_all(&self) {
        let mut map = self.decs.lock().unwrap();
        for (_, dec) in map.drain() {
            dec.stop("shutdown");
        }
    }

    pub async fn decode_bgra_frame(self: &Arc<Self>, w: u16, h: u16, mode: &str) -> Result<Arc<ScreenFrame>> {
        let lease = self.acquire(w, h, mode)?;
        lease.next_frame(0, Duration::from_secs(5)).await
    }

    pub fn encode_stream_packet(w: u16, h: u16, seq: u32, pix: &[u8]) -> Vec<u8> {
        let mut pkt = Vec::with_capacity(16 + pix.len());
        pkt.extend_from_slice(SCREEN_MAGIC);
        pkt.extend_from_slice(&w.to_le_bytes());
        pkt.extend_from_slice(&h.to_le_bytes());
        pkt.extend_from_slice(&(pix.len() as u32).to_le_bytes());
        pkt.extend_from_slice(&seq.to_le_bytes());
        pkt.extend_from_slice(pix);
        pkt
    }

    pub fn stream_bgra(
        self: Arc<Self>,
        w: u16,
        h: u16,
        fps: u32,
        mode: String,
    ) -> Result<mpsc::Receiver<Result<Bytes, std::io::Error>>> {
        let lease = self.acquire(w, h, &mode)?;
        let fps = fps.clamp(1, 30);
        let gap = Duration::from_secs_f64(1.0 / fps as f64);
        let (tx, rx) = mpsc::channel(2);

        tokio::spawn(async move {
            let mut last_seq = 0u64;
            let mut last_sent = Instant::now() - gap;
            loop {
                if tx.is_closed() {
                    break;
                }
                match lease.next_frame(last_seq, Duration::from_secs(5)).await {
                    Ok(fr) => {
                        let wait = gap.saturating_sub(last_sent.elapsed());
                        if !wait.is_zero() {
                            tokio::time::sleep(wait).await;
                        }
                        last_seq = fr.seq;
                        last_sent = Instant::now();
                        let pkt = Bytes::from(Self::encode_stream_packet(
                            fr.w,
                            fr.h,
                            fr.seq as u32,
                            &fr.pix,
                        ));
                        if tx.send(Ok(pkt)).await.is_err() {
                            break;
                        }
                    }
                    Err(_) => break,
                }
            }
        });

        Ok(rx)
    }
}

impl Decoder {
    fn stop(&self, why: &str) {
        if self.stopped.swap(true, Ordering::AcqRel) {
            return;
        }
        let _ = self.stop_tx.send(true);
        tracing::info!("screen: decoder {}x{} stopped ({why})", self.key.w, self.key.h);
    }
}

pub fn parse_proc_stat_ticks(raw: &str) -> Option<u64> {
    let rparen = raw.rfind(')')?;
    let fields: Vec<&str> = raw[rparen + 1..].split_whitespace().collect();
    // After ')': state is index 0 (field 3), utime is index 11 (field 14), stime is index 12 (field 15).
    if fields.len() < 13 {
        return None;
    }
    let ut = fields[11].parse::<u64>().ok()?;
    let st = fields[12].parse::<u64>().ok()?;
    Some(ut.saturating_add(st))
}

#[cfg(target_os = "linux")]
fn read_cpu_ticks(pid: u32) -> Option<u64> {
    let raw = std::fs::read_to_string(format!("/proc/{pid}/stat")).ok()?;
    parse_proc_stat_ticks(&raw)
}

#[cfg(not(target_os = "linux"))]
fn read_cpu_ticks(_pid: u32) -> Option<u64> {
    None
}

#[cfg(target_os = "linux")]
fn low_priority(pid: u32) {
    unsafe {
        libc::setpriority(libc::PRIO_PROCESS as _, pid as libc::id_t, 10);
    }
}

#[cfg(not(target_os = "linux"))]
fn low_priority(_pid: u32) {}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn validate_normalizes_legacy_modes_and_bounds() {
        let sf = ScreenFeed::new("", Hub::new());
        assert_eq!(sf.validate(0, 0, "").unwrap(), (440, 330, "key".into()));
        assert_eq!(sf.validate(440, 330, "auto").unwrap(), (440, 330, "key".into()));
        assert_eq!(sf.validate(440, 330, "full").unwrap(), (440, 330, "smooth".into()));
        assert!(sf.validate(12, 12, "key").is_err());
        assert!(sf.validate(441, 330, "key").is_err());
        assert!(sf.validate(440, 330, "bogus").is_err());
    }

    #[test]
    fn parse_proc_stat_extracts_utime_plus_stime() {
        let sample = "1234 (ffmpeg with spaces) S 1 1234 1234 0 -1 4194304 100 0 0 0 150 45 0 0 30 10 1 0 999";
        assert_eq!(parse_proc_stat_ticks(sample), Some(195));
        assert_eq!(parse_proc_stat_ticks("bad"), None);
    }
}
