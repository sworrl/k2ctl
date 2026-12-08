use std::path::Path;

use futures_util::StreamExt;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use tokio::io::AsyncWriteExt;

use crate::{OtaError, Result};

pub const DEFAULT_GITHUB_MANIFEST_URL: &str =
    "https://api.github.com/repos/sworrl/k2ctl/releases/latest";

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct OtaManifest {
    pub version: String,
    pub img_url: String,
    pub sha256: String,
    #[serde(default)]
    pub notes: String,
    #[serde(default)]
    pub min_version: Option<String>,
    #[serde(default)]
    pub published_at: Option<String>,
    #[serde(default)]
    pub size_bytes: Option<u64>,
}

#[derive(Debug, Clone, Deserialize)]
struct GithubRelease {
    tag_name: String,
    #[serde(default)]
    body: String,
    #[serde(default)]
    published_at: Option<String>,
    #[serde(default)]
    assets: Vec<GithubAsset>,
}

#[derive(Debug, Clone, Deserialize)]
struct GithubAsset {
    name: String,
    browser_download_url: String,
    #[serde(default)]
    size: u64,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
pub struct SemVer {
    pub major: u64,
    pub minor: u64,
    pub patch: u64,
    pub extra: u64,
}

impl SemVer {
    pub fn parse(raw: &str) -> Result<Self> {
        let trimmed = raw.trim().trim_start_matches(['v', 'V']);
        let core = trimmed.split(['-', '+']).next().unwrap_or(trimmed);
        let parts: Vec<&str> = core.split('.').collect();
        if parts.is_empty() || parts.len() > 4 {
            return Err(OtaError::InvalidManifest(format!(
                "invalid version string: {raw}"
            )));
        }
        let parse_num = |idx: usize| -> Result<u64> {
            match parts.get(idx) {
                Some(s) => s
                    .parse::<u64>()
                    .map_err(|_| OtaError::InvalidManifest(format!("invalid version: {raw}"))),
                None => Ok(0),
            }
        };
        Ok(Self {
            major: parse_num(0)?,
            minor: parse_num(1)?,
            patch: parse_num(2)?,
            extra: parse_num(3)?,
        })
    }
}

/// Return true when `candidate` is strictly newer than `current`.
pub fn is_newer(candidate: &str, current: &str) -> Result<bool> {
    let cand = SemVer::parse(candidate)?;
    let curr = SemVer::parse(current)?;
    Ok(cand > curr)
}

pub fn check_min_version(manifest: &OtaManifest, current: &str) -> Result<()> {
    if let Some(min_v) = manifest.min_version.as_deref() {
        if !min_v.trim().is_empty() {
            let cur = SemVer::parse(current)?;
            let req = SemVer::parse(min_v)?;
            if cur < req {
                return Err(OtaError::InvalidManifest(format!(
                    "current version {current} is older than required min_version {min_v}"
                )));
            }
        }
    }
    Ok(())
}

pub fn normalize_sha256(raw: &str) -> Result<String> {
    let token = raw
        .split_whitespace()
        .next()
        .unwrap_or("")
        .trim()
        .to_ascii_lowercase();
    if token.len() != 64 || !token.bytes().all(|b| b.is_ascii_hexdigit()) {
        return Err(OtaError::InvalidManifest(format!(
            "invalid sha256 digest: {raw}"
        )));
    }
    Ok(token)
}

pub async fn fetch_manifest(client: &reqwest::Client, url: &str) -> Result<OtaManifest> {
    let resp = client
        .get(url)
        .header("User-Agent", "openk2-ota/0.2")
        .header("Accept", "application/vnd.github+json, application/json")
        .send()
        .await?
        .error_for_status()?;

    let body = resp.text().await?;

    // Try direct OtaManifest JSON first.
    if let Ok(mut manifest) = serde_json::from_str::<OtaManifest>(&body) {
        manifest.sha256 = normalize_sha256(&manifest.sha256)?;
        SemVer::parse(&manifest.version)?;
        return Ok(manifest);
    }

    // Fallback: GitHub Releases API JSON.
    let rel: GithubRelease = serde_json::from_str(&body).map_err(|e| {
        OtaError::InvalidManifest(format!("unrecognized manifest JSON from {url}: {e}"))
    })?;

    if let Some(manifest_asset) = rel
        .assets
        .iter()
        .find(|a| a.name.eq_ignore_ascii_case("ota-manifest.json") || a.name.eq_ignore_ascii_case("manifest.json"))
    {
        let mut manifest: OtaManifest = client
            .get(&manifest_asset.browser_download_url)
            .header("User-Agent", "openk2-ota/0.2")
            .send()
            .await?
            .error_for_status()?
            .json()
            .await?;
        manifest.sha256 = normalize_sha256(&manifest.sha256)?;
        SemVer::parse(&manifest.version)?;
        return Ok(manifest);
    }

    let img_asset = rel
        .assets
        .iter()
        .find(|a| a.name.ends_with(".img") && !a.name.ends_with(".sig"))
        .ok_or_else(|| {
            OtaError::InvalidManifest(format!(
                "release {} has no .img or manifest.json asset",
                rel.tag_name
            ))
        })?;

    let sha_asset = rel
        .assets
        .iter()
        .find(|a| {
            a.name == format!("{}.sha256", img_asset.name)
                || a.name.eq_ignore_ascii_case("sha256sums.txt")
                || a.name.ends_with(".sha256")
        })
        .ok_or_else(|| {
            OtaError::InvalidManifest(format!(
                "release {} has no .sha256 asset for {}",
                rel.tag_name, img_asset.name
            ))
        })?;

    let sha_text = client
        .get(&sha_asset.browser_download_url)
        .header("User-Agent", "openk2-ota/0.2")
        .send()
        .await?
        .error_for_status()?
        .text()
        .await?;

    let sha_line = sha_text
        .lines()
        .find(|line| line.contains(&img_asset.name))
        .or_else(|| sha_text.lines().next())
        .unwrap_or("");
    let sha256 = normalize_sha256(sha_line)?;
    let version = rel.tag_name.trim_start_matches(['v', 'V']).to_string();
    SemVer::parse(&version)?;

    Ok(OtaManifest {
        version,
        img_url: img_asset.browser_download_url.clone(),
        sha256,
        notes: rel.body,
        min_version: None,
        published_at: rel.published_at,
        size_bytes: Some(img_asset.size),
    })
}

pub async fn download_and_verify<F>(
    client: &reqwest::Client,
    url: &str,
    expected_sha256: &str,
    dest_path: &Path,
    mut on_progress: F,
) -> Result<u64>
where
    F: FnMut(u64, Option<u64>),
{
    let expected = normalize_sha256(expected_sha256)?;
    if let Some(parent) = dest_path.parent() {
        tokio::fs::create_dir_all(parent).await?;
    }
    let tmp_path = dest_path.with_extension("img.tmp");
    let _ = tokio::fs::remove_file(&tmp_path).await;

    let resp = client
        .get(url)
        .header("User-Agent", "openk2-ota/0.2")
        .send()
        .await?
        .error_for_status()?;
    let total = resp.content_length();

    let mut file = tokio::fs::File::create(&tmp_path).await?;
    let mut hasher = Sha256::new();
    let mut written: u64 = 0;
    let mut stream = resp.bytes_stream();

    while let Some(chunk) = stream.next().await {
        let bytes = match chunk {
            Ok(b) => b,
            Err(e) => {
                let _ = tokio::fs::remove_file(&tmp_path).await;
                return Err(e.into());
            }
        };
        if let Err(e) = file.write_all(&bytes).await {
            let _ = tokio::fs::remove_file(&tmp_path).await;
            return Err(e.into());
        }
        hasher.update(&bytes);
        written += bytes.len() as u64;
        on_progress(written, total);
    }

    file.flush().await?;
    drop(file);

    let actual = hex::encode(hasher.finalize());
    if actual != expected {
        let _ = tokio::fs::remove_file(&tmp_path).await;
        return Err(OtaError::ChecksumMismatch { expected, actual });
    }

    tokio::fs::rename(&tmp_path, dest_path).await?;
    Ok(written)
}
