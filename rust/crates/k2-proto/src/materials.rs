use serde::Serialize;

pub const CFS_HUMIDITY_WARN: f64 = 40.0;
const FLEX_REASON: &str = "flexible filament bends and binds in the CFS tubes and hub; the K2 CFS does not support it. Load it on the external spool holder";

#[derive(Debug, Clone, Serialize, PartialEq)]
pub struct Family {
    pub name: &'static str,
    pub keys: &'static [&'static str],
    pub cfs: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub cfs_reason: Option<&'static str>,
    pub flexible: bool,
    pub nozzle_low_c: f64,
    pub nozzle_high_c: f64,
    pub hygroscopic: bool,
    pub abrasive: bool,
    pub enclosure: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub note: Option<&'static str>,
}

const FAMILIES: &[Family] = &[
    Family {
        name: "TPU",
        keys: &["TPU", "TPE", "TPC", "FLEX", "SOFT", "ELASTIC", "RUBBER"],
        cfs: false,
        cfs_reason: Some(FLEX_REASON),
        flexible: true,
        nozzle_low_c: 200.0,
        nozzle_high_c: 250.0,
        hygroscopic: true,
        abrasive: false,
        enclosure: false,
        note: Some("external spool holder only; slow (20-30 mm/s), direct drive"),
    },
    Family {
        name: "PA-CF",
        keys: &["PA-CF", "PA6-CF", "PA12-CF", "PAHT-CF", "NYLON-CF", "PA-GF", "NYLON-GF", "PACF", "PAGF"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 260.0,
        nozzle_high_c: 320.0,
        hygroscopic: true,
        abrasive: true,
        enclosure: true,
        note: Some("dry before use; hardened nozzle"),
    },
    Family {
        name: "PA",
        keys: &["PA", "NYLON", "PA6", "PA12", "PAHT"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 240.0,
        nozzle_high_c: 300.0,
        hygroscopic: true,
        abrasive: false,
        enclosure: true,
        note: Some("dry before use"),
    },
    Family {
        name: "PC-CF",
        keys: &["PC-CF", "PCCF"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 260.0,
        nozzle_high_c: 310.0,
        hygroscopic: true,
        abrasive: true,
        enclosure: true,
        note: None,
    },
    Family {
        name: "PC",
        keys: &["PC", "POLYCARBONATE"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 250.0,
        nozzle_high_c: 310.0,
        hygroscopic: true,
        abrasive: false,
        enclosure: true,
        note: None,
    },
    Family {
        name: "PET-CF",
        keys: &["PET-CF", "PETG-CF", "PETCF", "PETGCF", "PETG-GF"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 230.0,
        nozzle_high_c: 280.0,
        hygroscopic: false,
        abrasive: true,
        enclosure: false,
        note: None,
    },
    Family {
        name: "PETG",
        keys: &["PETG", "PCTG", "PET", "PETT"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 220.0,
        nozzle_high_c: 260.0,
        hygroscopic: false,
        abrasive: false,
        enclosure: false,
        note: None,
    },
    Family {
        name: "PLA-CF",
        keys: &["PLA-CF", "PLACF", "PLA-GF", "PLA-WOOD", "WOOD"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 190.0,
        nozzle_high_c: 240.0,
        hygroscopic: false,
        abrasive: true,
        enclosure: false,
        note: None,
    },
    Family {
        name: "PLA",
        keys: &["PLA", "PLA+", "HYPER PLA", "SILK", "MATTE PLA"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 185.0,
        nozzle_high_c: 235.0,
        hygroscopic: false,
        abrasive: false,
        enclosure: false,
        note: None,
    },
    Family {
        name: "ABS",
        keys: &["ABS", "ABS-GF", "ABS-CF"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 230.0,
        nozzle_high_c: 280.0,
        hygroscopic: false,
        abrasive: false,
        enclosure: true,
        note: None,
    },
    Family {
        name: "ASA",
        keys: &["ASA", "ASA-CF"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 240.0,
        nozzle_high_c: 280.0,
        hygroscopic: false,
        abrasive: false,
        enclosure: true,
        note: None,
    },
    Family {
        name: "PVA",
        keys: &["PVA", "BVOH"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 180.0,
        nozzle_high_c: 225.0,
        hygroscopic: true,
        abrasive: false,
        enclosure: false,
        note: Some("support material; dry before use"),
    },
    Family {
        name: "HIPS",
        keys: &["HIPS"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 220.0,
        nozzle_high_c: 260.0,
        hygroscopic: false,
        abrasive: false,
        enclosure: true,
        note: None,
    },
    Family {
        name: "PP",
        keys: &["PP", "POLYPROPYLENE"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 220.0,
        nozzle_high_c: 260.0,
        hygroscopic: false,
        abrasive: false,
        enclosure: false,
        note: Some("poor bed adhesion; PP tape or a PP sheet"),
    },
    Family {
        name: "PEEK",
        keys: &["PEEK", "PEI", "ULTEM", "PEKK", "PPS", "PPSU"],
        cfs: true,
        cfs_reason: None,
        flexible: false,
        nozzle_low_c: 360.0,
        nozzle_high_c: 450.0,
        hygroscopic: true,
        abrasive: false,
        enclosure: true,
        note: Some("beyond the K2 hotend and chamber"),
    },
];

pub fn classify(type_name: &str) -> Option<&'static Family> {
    let trimmed = type_name.trim().to_uppercase();
    if trimmed.is_empty() {
        return None;
    }
    let t = trimmed.replace('_', "-").replace("  ", " ");
    let tokens: Vec<&str> = t
        .split(|c: char| matches!(c, ' ' | '/' | ',' | '(' | ')'))
        .filter(|s| !s.is_empty())
        .collect();
    for f in FAMILIES {
        for &k in f.keys {
            let prefix_dash = t.starts_with(&format!("{k}-"))
                && !k.contains('-')
                && f.keys.iter().any(|fk| t.starts_with(fk));
            if t == k || t.starts_with(&format!("{k} ")) || prefix_dash {
                return Some(f);
            }
            if tokens.iter().any(|&tok| tok == k) {
                return Some(f);
            }
        }
    }
    for f in FAMILIES {
        for &k in f.keys {
            if k.len() >= 3 && t.contains(k) {
                return Some(f);
            }
        }
    }
    None
}

pub fn flexible(type_name: &str) -> bool {
    classify(type_name).is_some_and(|f| f.flexible)
}

pub fn cfs_allowed(type_name: &str) -> (bool, &'static str) {
    match classify(type_name) {
        Some(f) if !f.cfs => (false, f.cfs_reason.unwrap_or(FLEX_REASON)),
        _ => (true, ""),
    }
}

pub fn rules() -> &'static [Family] {
    FAMILIES
}

pub fn temp_note(type_name: &str, nozzle_c: f64) -> Option<String> {
    let f = classify(type_name)?;
    if nozzle_c <= 0.0 || f.nozzle_low_c == 0.0 {
        return None;
    }
    if nozzle_c < f.nozzle_low_c - 15.0 || nozzle_c > f.nozzle_high_c + 15.0 {
        Some(format!(
            "{} is usually printed at {}-{} C, the file says {} C",
            f.name, f.nozzle_low_c as i32, f.nozzle_high_c as i32, nozzle_c as i32
        ))
    } else {
        None
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn classify_specificity() {
        assert_eq!(classify("PLA-CF").unwrap().name, "PLA-CF");
        assert_eq!(classify("CR-PETG").unwrap().name, "PETG");
        assert_eq!(classify("EN-PLA+").unwrap().name, "PLA");
        assert!(flexible("TPU 95A"));
        assert!(!cfs_allowed("SainSmart TPU").0);
        assert!(cfs_allowed("PETG").0);
    }
}
