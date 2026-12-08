use std::collections::HashMap;
use std::path::Path;
use std::process::Command;
use std::time::Duration;

use anyhow::{bail, Context, Result};
use serde::Serialize;

use crate::config::WifiConfig;

#[derive(Debug, Clone, Serialize)]
pub struct WifiStatus {
    pub iface: String,
    pub state: String,
    pub ssid: String,
    pub bssid: String,
    pub ip: String,
    pub freq: i32,
    pub signal: i32,
}

#[derive(Debug, Clone, Serialize)]
pub struct WifiNetwork {
    pub ssid: String,
    pub bssid: String,
    pub freq: i32,
    pub signal: i32,
    pub secure: bool,
}

pub struct WifiManager {
    pub cfg: WifiConfig,
}

impl WifiManager {
    pub fn new(cfg: WifiConfig) -> Self {
        Self { cfg }
    }

    pub fn status(&self) -> Result<WifiStatus> {
        let out = self.cli(&["STATUS"])?;
        let kv = parse_kv(&out);
        let mut st = WifiStatus {
            iface: self.cfg.iface.clone(),
            state: kv.get("wpa_state").cloned().unwrap_or_default(),
            ssid: kv.get("ssid").cloned().unwrap_or_default(),
            bssid: kv.get("bssid").cloned().unwrap_or_default(),
            ip: kv.get("ip_address").cloned().unwrap_or_default(),
            freq: kv.get("freq").and_then(|s| s.parse().ok()).unwrap_or(0),
            signal: 0,
        };
        if let Ok(sig) = self.cli(&["SIGNAL_POLL"]) {
            let skv = parse_kv(&sig);
            st.signal = skv.get("RSSI").and_then(|s| s.parse().ok()).unwrap_or(0);
        }
        Ok(st)
    }

    pub fn scan(&self) -> Result<Vec<WifiNetwork>> {
        if let Err(e) = self.cli(&["SCAN"]) {
            if !e.to_string().contains("FAIL-BUSY") {
                return Err(e);
            }
        }
        std::thread::sleep(Duration::from_secs(3));
        let out = self.cli(&["SCAN_RESULTS"])?;
        Ok(parse_scan(&out))
    }

    pub fn connect(&self, ssid: &str, psk: &str, hidden: bool) -> Result<i32> {
        if ssid.is_empty() || ssid.len() > 32 {
            bail!("ssid must be 1 to 32 bytes");
        }
        let key = if psk.is_empty() {
            String::new()
        } else if psk.len() == 64 && psk.bytes().all(|b| b.is_ascii_hexdigit()) {
            psk.to_ascii_lowercase()
        } else if (8..=63).contains(&psk.len()) {
            hex_encode(&pbkdf2_sha1(psk.as_bytes(), ssid.as_bytes(), 4096, 32))
        } else {
            bail!("passphrase must be 8 to 63 characters, or 64 hex digits");
        };

        let mut id = self.find_network(ssid)?;
        if id < 0 {
            let out = self.cli(&["ADD_NETWORK"])?;
            id = out
                .lines()
                .last()
                .unwrap_or("")
                .trim()
                .parse()
                .context("parsing ADD_NETWORK response")?;
        }
        let sid = id.to_string();
        let ssid_hex = hex_encode(ssid.as_bytes());
        self.cli(&["SET_NETWORK", &sid, "ssid", &ssid_hex])?;
        if key.is_empty() {
            self.cli(&["SET_NETWORK", &sid, "key_mgmt", "NONE"])?;
        } else {
            self.cli(&["SET_NETWORK", &sid, "key_mgmt", "WPA-PSK"])?;
            self.cli(&["SET_NETWORK", &sid, "psk", &key])?;
        }
        if hidden {
            self.cli(&["SET_NETWORK", &sid, "scan_ssid", "1"])?;
        }
        self.cli(&["ENABLE_NETWORK", &sid])?;
        self.cli(&["SELECT_NETWORK", &sid])?;
        self.cli(&["SAVE_CONFIG"])?;
        Ok(id)
    }

    pub fn forget(&self, ssid: &str) -> Result<usize> {
        let mut count = 0;
        loop {
            let id = self.find_network(ssid)?;
            if id < 0 {
                break;
            }
            self.cli(&["REMOVE_NETWORK", &id.to_string()])?;
            count += 1;
        }
        if count > 0 {
            self.cli(&["SAVE_CONFIG"])?;
        }
        Ok(count)
    }

    pub fn ensure_supplicant(&self) -> Result<bool> {
        if !self.cfg.start_supplicant || proc_running("wpa_supplicant") {
            return Ok(false);
        }
        if !Path::new(&self.cfg.supplicant_conf).exists() {
            bail!("supplicant config missing: {}", self.cfg.supplicant_conf);
        }
        Command::new(&self.cfg.wpa_supplicant)
            .args([
                "-B",
                &format!("-i{}", self.cfg.iface),
                "-Dnl80211",
                "-c",
                &self.cfg.supplicant_conf,
            ])
            .status()?;
        if !proc_running("udhcpc") {
            let _ = Command::new(&self.cfg.udhcpc)
                .args(["-b", "-i", &self.cfg.iface])
                .status();
        }
        Ok(true)
    }

    fn find_network(&self, ssid: &str) -> Result<i32> {
        let out = self.cli(&["LIST_NETWORKS"])?;
        for line in out.lines() {
            let cols: Vec<&str> = line.trim_end_matches('\r').split('\t').collect();
            if cols.len() >= 2 {
                if let Ok(id) = cols[0].parse::<i32>() {
                    if cols[1] == ssid {
                        return Ok(id);
                    }
                }
            }
        }
        Ok(-1)
    }

    #[cfg(unix)]
    fn cli(&self, args: &[&str]) -> Result<String> {
        use std::os::unix::net::UnixDatagram;
        let cmd = args.join(" ");
        let target = Path::new(&self.cfg.ctrl_dir).join(&self.cfg.iface);
        let local = Path::new(&self.cfg.local_dir).join(format!(
            "k2core_wifi_{}_{}",
            std::process::id(),
            rand::random::<u32>()
        ));
        let _ = std::fs::remove_file(&local);
        let sock = UnixDatagram::bind(&local)?;
        let _cleanup = UnlinkGuard(local.clone());
        sock.set_read_timeout(Some(Duration::from_secs(5)))?;
        sock.connect(&target)?;
        sock.send(cmd.as_bytes())?;
        let mut buf = [0u8; 8192];
        let n = sock.recv(&mut buf)?;
        let reply = String::from_utf8_lossy(&buf[..n]).to_string();
        if reply.trim().starts_with("FAIL") {
            bail!("wpa_supplicant {}: {}", args[0], reply.trim());
        }
        Ok(reply)
    }

    #[cfg(not(unix))]
    fn cli(&self, _args: &[&str]) -> Result<String> {
        bail!("wifi control socket is only available on Linux")
    }
}

#[cfg(unix)]
struct UnlinkGuard(std::path::PathBuf);
#[cfg(unix)]
impl Drop for UnlinkGuard {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.0);
    }
}

fn proc_running(name: &str) -> bool {
    let Ok(entries) = std::fs::read_dir("/proc") else {
        return false;
    };
    for ent in entries.flatten() {
        let fname = ent.file_name();
        if fname.to_string_lossy().chars().all(|c| c.is_ascii_digit()) {
            if let Ok(comm) = std::fs::read_to_string(ent.path().join("comm")) {
                if comm.trim() == name {
                    return true;
                }
            }
        }
    }
    false
}

fn parse_kv(s: &str) -> HashMap<String, String> {
    s.lines()
        .filter_map(|l| l.trim_end_matches('\r').split_once('='))
        .map(|(k, v)| (k.to_string(), v.to_string()))
        .collect()
}

pub fn parse_scan(out: &str) -> Vec<WifiNetwork> {
    let mut best: HashMap<String, WifiNetwork> = HashMap::new();
    for line in out.lines() {
        let f: Vec<&str> = line.trim_end_matches('\r').split('\t').collect();
        if f.len() < 5 || f[0].matches(':').count() != 5 {
            continue;
        }
        let ssid = f[4].to_string();
        if ssid.is_empty() {
            continue;
        }
        let net = WifiNetwork {
            bssid: f[0].to_string(),
            freq: f[1].parse().unwrap_or(0),
            signal: f[2].parse().unwrap_or(0),
            secure: f[3].contains("WPA")
                || f[3].contains("RSN")
                || f[3].contains("WEP")
                || f[3].contains("SAE"),
            ssid: ssid.clone(),
        };
        if best.get(&ssid).map(|b| net.signal > b.signal).unwrap_or(true) {
            best.insert(ssid, net);
        }
    }
    let mut list: Vec<WifiNetwork> = best.into_values().collect();
    list.sort_by(|a, b| b.signal.cmp(&a.signal));
    list
}

fn hex_encode(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

// Compact pure-Rust SHA-1 + HMAC-SHA1 + PBKDF2-SHA1 for WPA-PSK derivation.
fn sha1(msg: &[u8]) -> [u8; 20] {
    let mut h = [0x67452301u32, 0xEFCDAB89, 0x98BADCFE, 0x10325476, 0xC3D2E1F0];
    let mut data = msg.to_vec();
    let bit_len = (msg.len() as u64) * 8;
    data.push(0x80);
    while (data.len() % 64) != 56 {
        data.push(0);
    }
    data.extend_from_slice(&bit_len.to_be_bytes());
    for chunk in data.chunks_exact(64) {
        let mut w = [0u32; 80];
        for i in 0..16 {
            w[i] = u32::from_be_bytes(chunk[i * 4..i * 4 + 4].try_into().unwrap());
        }
        for i in 16..80 {
            w[i] = (w[i - 3] ^ w[i - 8] ^ w[i - 14] ^ w[i - 16]).rotate_left(1);
        }
        let (mut a, mut b, mut c, mut d, mut e) = (h[0], h[1], h[2], h[3], h[4]);
        for (i, &wi) in w.iter().enumerate() {
            let (f, k) = match i {
                0..=19 => ((b & c) | ((!b) & d), 0x5A827999),
                20..=39 => (b ^ c ^ d, 0x6ED9EBA1),
                40..=59 => ((b & c) | (b & d) | (c & d), 0x8F1BBCDC),
                _ => (b ^ c ^ d, 0xCA62C1D6),
            };
            let temp = a
                .rotate_left(5)
                .wrapping_add(f)
                .wrapping_add(e)
                .wrapping_add(k)
                .wrapping_add(wi);
            e = d;
            d = c;
            c = b.rotate_left(30);
            b = a;
            a = temp;
        }
        h[0] = h[0].wrapping_add(a);
        h[1] = h[1].wrapping_add(b);
        h[2] = h[2].wrapping_add(c);
        h[3] = h[3].wrapping_add(d);
        h[4] = h[4].wrapping_add(e);
    }
    let mut out = [0u8; 20];
    for (i, val) in h.iter().enumerate() {
        out[i * 4..i * 4 + 4].copy_from_slice(&val.to_be_bytes());
    }
    out
}

fn hmac_sha1(key: &[u8], msg: &[u8]) -> [u8; 20] {
    let mut k_pad = [0u8; 64];
    if key.len() > 64 {
        k_pad[..20].copy_from_slice(&sha1(key));
    } else {
        k_pad[..key.len()].copy_from_slice(key);
    }
    let mut inner = Vec::with_capacity(64 + msg.len());
    inner.extend(k_pad.iter().map(|b| b ^ 0x36));
    inner.extend_from_slice(msg);
    let i_hash = sha1(&inner);

    let mut outer = Vec::with_capacity(64 + 20);
    outer.extend(k_pad.iter().map(|b| b ^ 0x5c));
    outer.extend_from_slice(&i_hash);
    sha1(&outer)
}

fn pbkdf2_sha1(pass: &[u8], salt: &[u8], iter: usize, dk_len: usize) -> Vec<u8> {
    let mut dk = Vec::with_capacity(dk_len);
    let mut block_idx = 1u32;
    while dk.len() < dk_len {
        let mut msg = Vec::with_capacity(salt.len() + 4);
        msg.extend_from_slice(salt);
        msg.extend_from_slice(&block_idx.to_be_bytes());
        let mut u = hmac_sha1(pass, &msg);
        let mut t = u;
        for _ in 1..iter {
            u = hmac_sha1(pass, &u);
            for (ti, ui) in t.iter_mut().zip(u.iter()) {
                *ti ^= *ui;
            }
        }
        let take = (dk_len - dk.len()).min(20);
        dk.extend_from_slice(&t[..take]);
        block_idx += 1;
    }
    dk
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn wpa_psk_vector() {
        let psk = pbkdf2_sha1(b"password", b"IEEE", 4096, 32);
        assert_eq!(
            hex_encode(&psk),
            "f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e"
        );
    }
}
