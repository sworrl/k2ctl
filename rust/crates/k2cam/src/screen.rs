use std::path::Path;
use std::process::Stdio;
use std::sync::Arc;

use anyhow::{bail, Result};
use tokio::io::AsyncWriteExt;
use tokio::process::Command;

use crate::hub::Hub;

pub const SCREEN_MAGIC: &[u8; 4] = b"K2SF";

pub struct ScreenFeed {
    pub ffmpeg: String,
    pub hub: Arc<Hub>,
}

impl ScreenFeed {
    pub fn new(ffmpeg: impl Into<String>, hub: Arc<Hub>) -> Self {
        Self {
            ffmpeg: ffmpeg.into(),
            hub,
        }
    }

    pub fn validate(&self, w: u16, h: u16, mode: &str) -> Result<(u16, u16, String)> {
        let w = if w == 0 { 440 } else { w };
        let h = if h == 0 { 330 } else { h };
        if w > 1280 || h > 720 || (w % 2) != 0 || (h % 2) != 0 {
            bail!("dimensions must be even and <= 1280x720");
        }
        let m = match mode {
            "" | "key" => "key",
            "smooth" => "smooth",
            _ => bail!("mode must be key or smooth"),
        };
        Ok((w, h, m.to_string()))
    }

    pub async fn decode_bgra_frame(&self, w: u16, h: u16) -> Result<(Vec<u8>, u64)> {
        if self.ffmpeg.is_empty() || !Path::new(&self.ffmpeg).exists() {
            bail!("ffmpeg unavailable for screen feed");
        }
        let Some(kf) = self.hub.last_keyframe() else {
            bail!("no keyframe yet");
        };
        let vf = format!(
            "scale={w}:{h}:force_original_aspect_ratio=decrease,pad={w}:{h}:(ow-iw)/2:(oh-ih)/2:black"
        );
        let mut child = Command::new(&self.ffmpeg)
            .args([
                "-hide_banner",
                "-loglevel",
                "error",
                "-threads",
                "1",
                "-f",
                "h264",
                "-i",
                "pipe:0",
                "-frames:v",
                "1",
                "-vf",
                &vf,
                "-pix_fmt",
                "bgra",
                "-f",
                "rawvideo",
                "pipe:1",
            ])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()?;

        let bytes = kf.annex_b();
        if let Some(mut stdin) = child.stdin.take() {
            let _ = stdin.write_all(&bytes).await;
            let _ = stdin.shutdown().await;
        }
        let out = child.wait_with_output().await?;
        let expect = (w as usize) * (h as usize) * 4;
        if !out.status.success() || out.stdout.len() < expect {
            bail!(
                "ffmpeg screen decode failed: {}",
                String::from_utf8_lossy(&out.stderr).trim()
            );
        }
        Ok((out.stdout[..expect].to_vec(), kf.seq))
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
}
