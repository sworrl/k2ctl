use regex::Regex;
use serde::{Deserialize, Serialize};
use std::collections::{BTreeSet, HashMap};
use std::fs::File;
use std::io::{BufRead, BufReader};
use std::path::Path;
use std::sync::OnceLock;

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct GcodeInfo {
    #[serde(skip)]
    pub path: String,
    pub size: u64,
    pub slicer: String,
    pub printer_model: String,
    pub nozzle_diameter: f64,
    pub max_z: f64,
    pub extruder_temp: f64,
    pub bed_temp: f64,
    pub chamber_temp: f64,
    pub max_extruder_seen: f64,
    pub max_bed_seen: f64,
    pub max_chamber_seen: f64,
    pub filament_types: Vec<String>,
    pub filament_colors: Vec<String>,
    pub tools_used: Vec<usize>,
    pub first_tool: i32,
    pub extrude_before_tool: bool,
    pub multicolor_method: i32,
    pub has_start_print: bool,
    pub start_print_has_temps: bool,
    pub home_before_move: bool,
    #[serde(skip)]
    pub comments: HashMap<String, String>,
}

const START_LOOKAHEAD: usize = 2000;

struct StartScan {
    first_tool: i32,
    extruded: bool,
    after: usize,
    rel_e: bool,
    last_e: f64,
}

impl StartScan {
    fn new() -> Self {
        Self {
            first_tool: -1,
            extruded: false,
            after: 0,
            rel_e: false,
            last_e: 0.0,
        }
    }

    fn done(&self) -> bool {
        self.first_tool >= 0 || (self.extruded && self.after > START_LOOKAHEAD)
    }

    fn line(&mut self, word: &str, up: &str) {
        if self.first_tool >= 0 {
            return;
        }
        if self.extruded {
            self.after += 1;
        }
        match word {
            "M83" => {
                self.rel_e = true;
                return;
            }
            "M82" => {
                self.rel_e = false;
                return;
            }
            "G92" => {
                if let Some(e) = e_value(up) {
                    self.last_e = e;
                }
                return;
            }
            "G0" | "G1" | "G2" | "G3" => {
                if let Some(e) = e_value(up) {
                    if (self.rel_e && e > 0.0) || (!self.rel_e && e > self.last_e) {
                        self.extruded = true;
                    }
                    if !self.rel_e {
                        self.last_e = e;
                    }
                }
                return;
            }
            _ => {}
        }
        if let Some(t) = parse_tool_word(word) {
            self.first_tool = t as i32;
        }
    }
}

fn parse_tool_word(word: &str) -> Option<usize> {
    let rest = word.strip_prefix('T')?;
    if !rest.is_empty() && rest.len() <= 2 && rest.bytes().all(|b| b.is_ascii_digit()) {
        rest.parse().ok()
    } else {
        None
    }
}

fn e_value(up: &str) -> Option<f64> {
    static RE_E: OnceLock<Regex> = OnceLock::new();
    let re = RE_E.get_or_init(|| Regex::new(r"\bE(\d*\.?\d+)").unwrap());
    re.captures(up)?.get(1)?.as_str().parse().ok()
}

fn s_value(up: &str) -> Option<f64> {
    static RE_S: OnceLock<Regex> = OnceLock::new();
    let re = RE_S.get_or_init(|| Regex::new(r"\bS(-?\d+(\.\d+)?)").unwrap());
    re.captures(up)?.get(1)?.as_str().parse().ok()
}

fn command_word(raw: &str) -> Option<(String, String)> {
    let mut line = raw.trim();
    if line.is_empty() || line.starts_with(';') {
        return None;
    }
    if let Some(i) = line.find(';') {
        line = line[..i].trim();
    }
    if line.is_empty() {
        return None;
    }
    let up = line.to_uppercase();
    let word = up.split_whitespace().next()?.to_string();
    Some((up, word))
}

pub fn read_start(path: &Path) -> std::io::Result<(i32, bool)> {
    let f = File::open(path)?;
    let reader = BufReader::new(f);
    let mut st = StartScan::new();
    for line in reader.lines() {
        let line = line?;
        if let Some((up, word)) = command_word(&line) {
            st.line(&word, &up);
            if st.done() {
                break;
            }
        }
    }
    Ok((st.first_tool, st.extruded))
}

pub fn read_file(path: &Path) -> std::io::Result<GcodeInfo> {
    let f = File::open(path)?;
    let size = f.metadata()?.len();
    let mut info = parse_reader(BufReader::new(f))?;
    info.path = path.to_string_lossy().into_owned();
    info.size = size;
    Ok(info)
}

pub fn parse_reader<R: BufRead>(reader: R) -> std::io::Result<GcodeInfo> {
    static RE_COMMENT: OnceLock<Regex> = OnceLock::new();
    static RE_START_TEMP: OnceLock<Regex> = OnceLock::new();
    let re_comment =
        RE_COMMENT.get_or_init(|| Regex::new(r"^;\s*([A-Za-z_][A-Za-z0-9_ ]*?)\s*[=:]\s*(.*)$").unwrap());
    let re_start_temp =
        RE_START_TEMP.get_or_init(|| Regex::new(r"(?i)\b(EXTRUDER_TEMP|BED_TEMP)=(-?\d+(\.\d+)?)").unwrap());

    let mut info = GcodeInfo {
        first_tool: -1,
        ..Default::default()
    };
    let mut tools = BTreeSet::new();
    let mut moved = false;
    let mut start = StartScan::new();

    for (idx, line_res) in reader.lines().enumerate() {
        let line_no = idx + 1;
        let raw = line_res?;
        let line = raw.trim();
        if line.is_empty() {
            continue;
        }
        if line.starts_with(';') {
            if line_no <= 5 && info.slicer.is_empty() {
                let low = line.to_lowercase();
                if let Some(pos) = low.find("generated by") {
                    info.slicer = line[pos + "generated by".len()..].trim().to_string();
                }
            }
            if let Some(caps) = re_comment.captures(line) {
                let k = caps[1].trim().to_lowercase();
                info.comments.entry(k).or_insert_with(|| caps[2].trim().to_string());
            }
            continue;
        }
        let Some((up, word)) = command_word(line) else {
            continue;
        };
        start.line(&word, &up);
        match word.as_str() {
            "START_PRINT" => {
                info.has_start_print = true;
                if !moved {
                    info.home_before_move = true;
                }
                let (mut has_e, mut has_b) = (false, false);
                for caps in re_start_temp.captures_iter(&up) {
                    let v: f64 = caps[2].parse().unwrap_or(0.0);
                    if caps[1].eq_ignore_ascii_case("EXTRUDER_TEMP") {
                        has_e = true;
                        info.extruder_temp = v;
                        info.max_extruder_seen = info.max_extruder_seen.max(v);
                    } else {
                        has_b = true;
                        info.bed_temp = v;
                        info.max_bed_seen = info.max_bed_seen.max(v);
                    }
                }
                info.start_print_has_temps = has_e && has_b;
            }
            "G28" => {
                if !moved {
                    info.home_before_move = true;
                }
            }
            "G0" | "G1" | "G2" | "G3" => {
                moved = true;
            }
            "M104" | "M109" => {
                if let Some(v) = s_value(&up) {
                    info.max_extruder_seen = info.max_extruder_seen.max(v);
                }
            }
            "M140" | "M190" => {
                if let Some(v) = s_value(&up) {
                    info.max_bed_seen = info.max_bed_seen.max(v);
                }
            }
            "M141" | "M191" => {
                if let Some(v) = s_value(&up) {
                    info.max_chamber_seen = info.max_chamber_seen.max(v);
                    if info.chamber_temp == 0.0 {
                        info.chamber_temp = v;
                    }
                }
            }
            _ => {
                if let Some(t) = parse_tool_word(&word) {
                    tools.insert(t);
                }
            }
        }
    }
    populate_from_comments(&mut info);
    info.first_tool = start.first_tool;
    info.extrude_before_tool = start.extruded;
    info.tools_used = tools.into_iter().collect();
    Ok(info)
}

fn populate_from_comments(info: &mut GcodeInfo) {
    let c = &info.comments;
    info.printer_model = first_comment(c, &["printer_model", "printer_settings_id"]);
    info.nozzle_diameter = first_num(c, &["nozzle_diameter"]);
    info.max_z = first_num(c, &["max_z_height", "maxz"]);
    if info.extruder_temp == 0.0 {
        info.extruder_temp = first_num(c, &["nozzle_temperature_initial_layer", "first_layer_temperature"]);
    }
    if info.bed_temp == 0.0 {
        info.bed_temp = first_num(
            c,
            &[
                "bed_temperature_initial_layer_single",
                "first_layer_bed_temperature",
                "hot_plate_temp_initial_layer",
            ],
        );
    }
    info.filament_types = split_list(&first_comment(c, &["filament_type"]));
    info.filament_colors = split_list(&first_comment(c, &["filament_colour", "filament_color"]));
    let mc = first_comment(c, &["multicolor_method"]);
    if !mc.is_empty() {
        info.multicolor_method = mc.parse().unwrap_or(0);
    }
    info.max_extruder_seen = info.max_extruder_seen.max(info.extruder_temp);
    info.max_bed_seen = info.max_bed_seen.max(info.bed_temp);
}

fn first_comment(c: &HashMap<String, String>, keys: &[&str]) -> String {
    for k in keys {
        if let Some(v) = c.get(*k) {
            if !v.is_empty() {
                return v.clone();
            }
        }
    }
    String::new()
}

fn first_num(c: &HashMap<String, String>, keys: &[&str]) -> f64 {
    for k in keys {
        let v = first_comment(c, &[k]);
        if v.is_empty() {
            continue;
        }
        if let Some(part) = v.split([',', ';']).next() {
            if let Ok(f) = part.trim().parse::<f64>() {
                return f;
            }
        }
    }
    0.0
}

fn split_list(v: &str) -> Vec<String> {
    if v.is_empty() {
        return Vec::new();
    }
    v.split([';', ','])
        .map(|p| p.trim().trim_matches('"').to_string())
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Cursor;

    #[test]
    fn parse_sample_gcode() {
        let gcode = "; generated by Creality Print 7.3\n; printer_model = Creality K2\n; nozzle_diameter = 0.4\n; filament_type = PETG\n; max_z_height = 108.0\nSTART_PRINT EXTRUDER_TEMP=250 BED_TEMP=70\nM83\nG1 E2.0 F300\n";
        let info = parse_reader(Cursor::new(gcode)).unwrap();
        assert_eq!(info.printer_model, "Creality K2");
        assert_eq!(info.nozzle_diameter, 0.4);
        assert_eq!(info.filament_types, vec!["PETG"]);
        assert!(info.has_start_print);
        assert!(info.start_print_has_temps);
        assert!(info.home_before_move);
        assert_eq!(info.first_tool, -1);
        assert!(info.extrude_before_tool);
    }
}
