use std::path::Path;
use std::process::Stdio;
use std::sync::Arc;

use anyhow::{bail, Result};
use tokio::io::AsyncWriteExt;
use tokio::process::Command;

use crate::hub::Hub;

#[derive(Clone)]
pub struct Snapshotter {
    pub ffmpeg: String,
    pub hub: Arc<Hub>,
}

impl Snapshotter {
    pub fn new(ffmpeg: impl Into<String>, hub: Arc<Hub>) -> Self {
        Self {
            ffmpeg: ffmpeg.into(),
            hub,
        }
    }

    pub fn jpeg_available(&self) -> (bool, String) {
        if self.ffmpeg.is_empty() {
            return (false, "ffmpeg disabled".into());
        }
        if Path::new(&self.ffmpeg).exists() {
            (true, self.ffmpeg.clone())
        } else {
            (false, format!("{} not found", self.ffmpeg))
        }
    }

    pub fn h264(&self) -> Option<Vec<u8>> {
        self.hub.last_keyframe().map(|f| f.annex_b())
    }

    pub async fn jpeg(&self) -> Result<Vec<u8>> {
        let (ok, why) = self.jpeg_available();
        if !ok {
            bail!("{why}");
        }
        let Some(key) = self.h264() else {
            bail!("no keyframe available yet");
        };
        let mut child = Command::new(&self.ffmpeg)
            .args([
                "-hide_banner",
                "-loglevel",
                "error",
                "-f",
                "h264",
                "-i",
                "pipe:0",
                "-frames:v",
                "1",
                "-f",
                "image2pipe",
                "-vcodec",
                "mjpeg",
                "-q:v",
                "4",
                "pipe:1",
            ])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .spawn()?;

        if let Some(mut stdin) = child.stdin.take() {
            let _ = stdin.write_all(&key).await;
            let _ = stdin.shutdown().await;
        }
        let out = child.wait_with_output().await?;
        if !out.status.success() || out.stdout.is_empty() {
            let err = String::from_utf8_lossy(&out.stderr);
            bail!("ffmpeg jpeg failed: {}", err.trim());
        }
        Ok(out.stdout)
    }
}
