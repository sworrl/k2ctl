use regex::Regex;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::sync::OnceLock;

pub const CODE_KLIPPY_SHUTDOWN: i32 = 9001;
pub const CODE_RUNOUT: i32 = 9002;
pub const CODE_PREP_FAILED: i32 = 9003;
pub const CODE_HEATERS_OFF: i32 = 9004;
pub const CODE_START_CHECK: i32 = 9005;
pub const CODE_NOT_PAUSED: i32 = 9006;
pub const CODE_POWER_LOSS: i32 = 9007;
pub const CODE_CFS_OP_FAILED: i32 = 9008;
pub const CODE_FLEX_IN_CFS: i32 = 9009;
pub const CODE_EMPTY_HEAD: i32 = 9010;
pub const CODE_FEED_WARN: i32 = 9020;
pub const CODE_FEED_ACT: i32 = 9021;
pub const CODE_OTA_FAILED: i32 = 9030;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FaultEntry {
    #[serde(default)]
    pub key: Option<i32>,
    #[serde(default)]
    pub code: Option<i32>,
    pub source: String,
    pub severity: String,
    pub message: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FaultRecord {
    pub id: String,
    pub time: String,
    pub code: i32,
    #[serde(default)]
    pub key: String,
    pub source: String,
    pub severity: String,
    pub message: String,
    #[serde(default)]
    pub raw_msg: String,
    #[serde(default)]
    pub values: Vec<serde_json::Value>,
    pub printing: bool,
    pub action: String,
    pub acknowledged: bool,
}

#[derive(Debug, Clone)]
pub struct ParsedKlipperFault {
    pub key_num: i32,
    pub key: String,
    pub msg: String,
    pub values: Vec<serde_json::Value>,
}

struct Catalog {
    by_key: HashMap<i32, FaultEntry>,
    by_code: HashMap<i32, FaultEntry>,
}

fn catalog() -> &'static Catalog {
    static CAT: OnceLock<Catalog> = OnceLock::new();
    CAT.get_or_init(|| {
        let entries: Vec<FaultEntry> =
            serde_json::from_str(include_str!("codes.json")).unwrap_or_default();
        let mut by_key = HashMap::new();
        let mut by_code = HashMap::new();
        for e in entries {
            if let Some(k) = e.key {
                by_key.insert(k, e.clone());
                by_code.insert(2000 + k, e.clone());
            }
            if let Some(c) = e.code {
                by_code.insert(c, e);
            }
        }
        Catalog { by_key, by_code }
    })
}

pub fn lookup_key(key_num: i32) -> Option<&'static FaultEntry> {
    catalog().by_key.get(&key_num)
}

pub fn lookup_code(code: i32) -> Option<&'static FaultEntry> {
    catalog().by_code.get(&code)
}

pub fn parse_klipper_fault_line(line: &str) -> Option<ParsedKlipperFault> {
    static RE_KEY: OnceLock<Regex> = OnceLock::new();
    let trimmed = line.trim();
    let json_start = trimmed.find('{')?;
    let json_end = trimmed.rfind('}')?;
    if json_end <= json_start {
        return None;
    }
    let slice = &trimmed[json_start..=json_end];
    let normalized = if slice.contains('\'') && !slice.contains('"') {
        slice.replace('\'', "\"")
    } else {
        slice.to_string()
    };
    let val: serde_json::Value = serde_json::from_str(&normalized).ok().or_else(|| {
        // Handle mixed quotes in values like ['e'] inside JSON
        let re = Regex::new(r"\['([^']*)'\]").ok()?;
        let fixed = re.replace_all(slice, "[\"$1\"]");
        serde_json::from_str(&fixed).ok()
    })?;
    let key_str = val.get("code")?.as_str()?.trim().to_string();
    let re = RE_KEY.get_or_init(|| Regex::new(r"(?i)^key(\d+)$").unwrap());
    let caps = re.captures(&key_str)?;
    let key_num: i32 = caps.get(1)?.as_str().parse().ok()?;
    let msg = val
        .get("msg")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let values = val
        .get("values")
        .and_then(|v| v.as_array())
        .cloned()
        .unwrap_or_default();
    Some(ParsedKlipperFault {
        key_num,
        key: format!("key{key_num}"),
        msg,
        values,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn lookup_known_faults() {
        let e = lookup_key(865).expect("key865");
        assert_eq!(e.source, "box");
        assert_eq!(e.severity, "error");
        assert!(e.message.contains("unload failed"));
        assert_eq!(lookup_code(2865).unwrap().message, e.message);
        assert_eq!(lookup_code(9010).unwrap().source, "k2core");
    }

    #[test]
    fn parse_klipper_line() {
        let p = parse_klipper_fault_line(
            r#"!! {"code":"key865", "msg":"retrude error, failed to exit connections", "values": [1, "A"]}"#,
        )
        .unwrap();
        assert_eq!(p.key_num, 865);
        assert_eq!(p.key, "key865");
        assert_eq!(p.values.len(), 2);

        let p2 = parse_klipper_fault_line(
            r#"{"code":"key798", "msg":"Motor connection failed", "values":['e']}"#,
        )
        .unwrap();
        assert_eq!(p2.key_num, 798);
    }
}
