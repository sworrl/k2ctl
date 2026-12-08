use crate::printer::{as_float, as_string, PrinterSnapshot};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;

const LETTERS: &[u8] = b"ABCD";

const GENERIC_CODES: &[(&str, &str)] = &[
    ("PLA", "000001"),
    ("PLA-SILK", "000002"),
    ("SILK", "000002"),
    ("PETG", "000003"),
    ("ABS", "000004"),
    ("TPU", "000005"),
    ("PLA-CF", "000006"),
    ("ASA", "000007"),
    ("PA", "000008"),
    ("NYLON", "000008"),
    ("BVOH", "000010"),
    ("PVA", "000011"),
    ("PET-CF", "000013"),
    ("PETG-CF", "000014"),
    ("PAHT-CF", "000016"),
    ("PA-CF", "000016"),
    ("PP", "000019"),
    ("PET", "000020"),
    ("PETG-GF", "000027"),
    ("PLA-HT-GF", "000040"),
    ("ABS-GF", "000041"),
    ("ABS-CF", "000042"),
    ("PET-GF15", "000043"),
    ("PET-GF", "000043"),
    ("PC-CF", "000044"),
    ("PC", "000044"),
    ("ABS-FR", "000045"),
];

pub fn tool_slot(n: usize) -> Result<String, String> {
    if n > 15 {
        return Err(format!("tool T{n} is outside T0..T15"));
    }
    Ok(format!("T{}{}", n / 4 + 1, LETTERS[n % 4] as char))
}

pub fn parse_slot(s: &str) -> Option<(u8, char)> {
    let up = s.trim().to_uppercase();
    let b = up.as_bytes();
    if b.len() == 3 && b[0] == b'T' && (b'1'..=b'4').contains(&b[1]) && (b'A'..=b'D').contains(&b[2]) {
        Some((b[1] - b'0', b[2] as char))
    } else {
        None
    }
}

pub fn slot_mask(letter: char) -> u8 {
    match letter.to_ascii_uppercase() {
        'A' => 1,
        'B' => 2,
        'C' => 4,
        'D' => 8,
        _ => 0,
    }
}

pub fn normalize_map(input: &HashMap<String, String>) -> Result<HashMap<String, String>, String> {
    let mut out = HashMap::new();
    for (k, v) in input {
        let mut key = k.trim().to_uppercase();
        if let Some(rest) = key.strip_prefix('T') {
            if let Ok(n) = rest.parse::<usize>() {
                key = tool_slot(n)?;
            }
        }
        if parse_slot(&key).is_none() {
            return Err(format!("bad tool {k:?}"));
        }
        let val = v.trim().to_uppercase();
        if parse_slot(&val).is_none() {
            return Err(format!("bad slot {v:?} for {k}"));
        }
        if let Some(prev) = out.get(&key) {
            if prev != &val {
                return Err(format!("tool {key} mapped twice"));
            }
        }
        out.insert(key, val);
    }
    Ok(out)
}

pub fn material_code(s: &str) -> Option<String> {
    let t = s.trim();
    if t.len() == 6 && t.bytes().all(|b| b.is_ascii_digit()) {
        Some(t.to_string())
    } else {
        None
    }
}

pub fn generic_name(code: &str) -> Option<&'static str> {
    GENERIC_CODES
        .iter()
        .filter(|(_, c)| *c == code)
        .min_by_key(|(k, _)| k.len())
        .map(|(k, _)| *k)
}

pub fn generic_code(type_name: &str) -> Option<&'static str> {
    let t = type_name.trim().to_uppercase().replace(['_', ' '], "-");
    if let Some((_, c)) = GENERIC_CODES.iter().find(|(k, _)| *k == t) {
        return Some(*c);
    }
    let mut best: Option<(&'static str, usize)> = None;
    for &(k, c) in GENERIC_CODES {
        if best.is_some_and(|(_, bl)| k.len() <= bl) {
            continue;
        }
        if t.starts_with(k) || t.contains(&format!("-{k}")) || t.ends_with(k) {
            best = Some((c, k.len()));
        }
    }
    best.map(|(c, _)| c)
}

pub fn box_color(s: &str) -> Option<String> {
    let t = s.trim().strip_prefix('#').unwrap_or(s.trim());
    if t.len() == 6 && t.bytes().all(|b| b.is_ascii_hexdigit()) {
        Some(format!("0{}", t.to_lowercase()))
    } else {
        None
    }
}

pub fn web_color(s: &str) -> String {
    let mut t = s.trim();
    if t.len() == 7 && t.starts_with('0') {
        t = &t[1..];
    }
    if t.len() == 6 && t.bytes().all(|b| b.is_ascii_hexdigit()) {
        format!("#{}", t.to_lowercase())
    } else {
        String::new()
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct CfsSlot {
    pub slot: String,
    pub name: String,
    pub material_code: String,
    pub material_type: String,
    pub color: String,
    pub vendor: String,
    pub remain: String,
    pub loaded: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct CfsUnit {
    pub id: u8,
    pub connected: bool,
    pub temp_c: f64,
    pub humidity: f64,
    pub slots: Vec<CfsSlot>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct CfsRack {
    pub material_code: String,
    pub color: String,
    pub vendor: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct CfsView {
    pub present: bool,
    pub enable: i32,
    pub auto_refill: i32,
    pub map: HashMap<String, String>,
    pub units: Vec<CfsUnit>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub rack: Option<CfsRack>,
}

impl CfsView {
    pub fn from_snapshot(sn: &PrinterSnapshot) -> Self {
        let mut v = CfsView::default();
        if let Some(r) = sn.obj("filament_rack") {
            v.rack = Some(CfsRack {
                material_code: as_string(r.get("material_type")),
                color: web_color(&as_string(r.get("color_value"))),
                vendor: as_string(r.get("vender")),
            });
        }
        let Some(box_obj) = sn.obj("box") else {
            return v;
        };
        v.present = as_string(box_obj.get("state")) == "connect";
        if let Some(f) = as_float(box_obj.get("enable")) {
            v.enable = f as i32;
        }
        if let Some(f) = as_float(box_obj.get("auto_refill")) {
            v.auto_refill = f as i32;
        }
        if let Some(m) = box_obj.get("map").and_then(|x| x.as_object()) {
            for (k, val) in m {
                v.map.insert(k.clone(), as_string(Some(val)));
            }
        }
        let types = type_names(box_obj.get("same_material"));
        for id in 1..=4u8 {
            let key = format!("T{id}");
            let Some(u) = box_obj.get(&key).and_then(|x| x.as_object()) else {
                continue;
            };
            let connected = as_string(u.get("state")) == "connect";
            let temp_c = as_float(u.get("temperature")).unwrap_or(0.0);
            let humidity = as_float(u.get("dry_and_humidity")).unwrap_or(0.0);
            let codes = str_list(u.get("material_type"));
            let colors = str_list(u.get("color_value"));
            let vendors = str_list(u.get("vender"));
            let remains = str_list(u.get("remain_len"));
            let mut slots = Vec::with_capacity(4);
            for (i, &l) in LETTERS.iter().enumerate() {
                let letter = l as char;
                let name = format!("T{id}{letter}");
                let material_code = codes.get(i).cloned().unwrap_or_default();
                let loaded = connected
                    && !material_code.is_empty()
                    && material_code != "-1"
                    && material_code != "None";
                slots.push(CfsSlot {
                    slot: letter.to_string(),
                    name: name.clone(),
                    material_code,
                    material_type: types.get(&name).cloned().unwrap_or_default(),
                    color: web_color(colors.get(i).map(String::as_str).unwrap_or("")),
                    vendor: vendors.get(i).cloned().unwrap_or_default(),
                    remain: remains.get(i).cloned().unwrap_or_default(),
                    loaded,
                });
            }
            v.units.push(CfsUnit {
                id,
                connected,
                temp_c,
                humidity,
                slots,
            });
        }
        v.units.sort_by_key(|u| u.id);
        v
    }

    pub fn slot(&self, name: &str) -> Option<(&CfsUnit, &CfsSlot)> {
        let (id, letter) = parse_slot(name)?;
        let u = self.units.iter().find(|u| u.id == id)?;
        let s = u.slots.iter().find(|s| s.slot.starts_with(letter))?;
        Some((u, s))
    }

    pub fn mapped(&self, name: &str) -> String {
        self.map
            .get(name)
            .filter(|s| !s.is_empty())
            .cloned()
            .unwrap_or_else(|| name.to_string())
    }
}

fn type_names(v: Option<&serde_json::Value>) -> HashMap<String, String> {
    let mut out = HashMap::new();
    let Some(rows) = v.and_then(|x| x.as_array()) else {
        return out;
    };
    for r in rows {
        let Some(row) = r.as_array() else { continue };
        if row.len() < 4 {
            continue;
        }
        let name = as_string(Some(&row[3]));
        if let Some(slots) = row[2].as_array() {
            for s in slots {
                out.insert(as_string(Some(s)), name.clone());
            }
        }
    }
    out
}

fn str_list(v: Option<&serde_json::Value>) -> Vec<String> {
    v.and_then(|x| x.as_array())
        .map(|arr| arr.iter().map(|x| as_string(Some(x))).collect())
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn slot_and_code_helpers() {
        assert_eq!(tool_slot(0).unwrap(), "T1A");
        assert_eq!(tool_slot(5).unwrap(), "T2B");
        assert_eq!(generic_code("PETG-CF"), Some("000014"));
        assert_eq!(generic_code("TPU 95A"), Some("000005"));
        assert_eq!(web_color("0ff1e1e"), "#ff1e1e");
        assert_eq!(box_color("#1B04AE").unwrap(), "01b04ae");
    }
}
