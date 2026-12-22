use std::collections::HashMap;
use std::sync::Arc;

use chrono::Utc;
use k2_proto::cfs::CfsView;
use k2_proto::printer::PrinterSnapshot;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::store::{recommended_fans, BayStore, Catalog};

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct Temp {
    pub actual: f64,
    pub target: f64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max: Option<f64>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct Slot {
    pub id: i32,
    pub label: String,
    pub vendor: String,
    #[serde(rename = "type")]
    pub material_type: String,
    pub name: String,
    pub color: String,
    #[serde(skip_serializing_if = "Vec::is_empty", default)]
    pub colors: Vec<String>,
    pub rfid: String,
    pub min_temp: i32,
    pub max_temp: i32,
    pub pressure: f64,
    pub percent: i32,
    pub selected: bool,
    pub state: i32,
    pub editable: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct BoxView {
    pub id: i32,
    pub name: String,
    #[serde(rename = "type")]
    pub box_type: i32,
    pub state: i32,
    pub temp: f64,
    pub humidity: f64,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub serial: String,
    pub slots: Vec<Slot>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct CfsStatus {
    pub connected: bool,
    pub enabled: bool,
    pub boxes: Vec<BoxView>,
    #[serde(skip_serializing_if = "HashMap::is_empty", default)]
    pub tool_map: HashMap<String, String>,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub active: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ChamberHeater {
    pub name: String,
    pub temp: f64,
    pub target: f64,
    pub power: f64,
    pub max: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ChamberStatus {
    pub temp: f64,
    pub min_seen: f64,
    pub max_seen: f64,
    pub fan_on: bool,
    pub fan_speed: f64,
    pub fan_target: f64,
    pub fan_enabled: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub heater: Option<ChamberHeater>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct PrinterInfo {
    pub hostname: String,
    pub name: String,
    pub model: String,
    pub state: String,
    pub raw_state: i32,
    pub connected: bool,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub klipper: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub firmware: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct JobStatus {
    pub file: String,
    pub state: String,
    pub progress: f64,
    pub layer: i32,
    pub total_layers: i32,
    pub time_left_s: i64,
    pub elapsed_s: i64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub started_at: Option<i64>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct Fan {
    pub on: bool,
    pub pct: i32,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct FanRec {
    pub part: i32,
    pub aux: i32,
    pub chamber: i32,
    pub source: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct FanCtrl {
    pub part: Fan,
    pub aux: Fan,
    pub chamber: Fan,
    pub recommended: FanRec,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct Stage {
    pub key: String,
    pub group: String,
    pub text: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub detail: String,
    pub progress: f64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub step: Option<i32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub steps: Option<i32>,
    pub setup: bool,
    pub source: String,
    pub since: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub fault: String,
    pub faults: i32,
    pub hot: bool,
    pub nozzle_c: f64,
    pub light: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub light_off_s: Option<i64>,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub prompt: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub prompt_wait: Option<bool>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Status {
    pub printer: PrinterInfo,
    pub temps: HashMap<String, Temp>,
    pub chamber: ChamberStatus,
    pub job: JobStatus,
    pub cfs: CfsStatus,
    pub light: bool,
    pub fans: HashMap<String, i32>,
    pub fan_on: HashMap<String, bool>,
    pub fan_ctrl: FanCtrl,
    pub speed_pct: i32,
    pub flow_pct: i32,
    pub position: String,
    pub errors: Vec<String>,
    pub sources: HashMap<String, bool>,
    pub sensors: HashMap<String, Value>,
    pub device: Value,
    pub stage: Stage,
    pub updated_at: String,
}

impl Default for Status {
    fn default() -> Self {
        Self {
            printer: PrinterInfo {
                hostname: "k2".into(),
                name: "Creality K2".into(),
                model: "Creality K2".into(),
                state: "offline".into(),
                raw_state: 0,
                connected: false,
                klipper: String::new(),
                firmware: env!("CARGO_PKG_VERSION").into(),
            },
            temps: HashMap::new(),
            chamber: ChamberStatus::default(),
            job: JobStatus::default(),
            cfs: CfsStatus::default(),
            light: false,
            fans: HashMap::from([
                ("part".into(), 0),
                ("aux".into(), 0),
                ("case".into(), 0),
            ]),
            fan_on: HashMap::from([
                ("part".into(), false),
                ("aux".into(), false),
                ("case".into(), false),
            ]),
            fan_ctrl: FanCtrl::default(),
            speed_pct: 100,
            flow_pct: 100,
            position: String::new(),
            errors: Vec::new(),
            sources: HashMap::new(),
            sensors: HashMap::new(),
            device: json!({}),
            stage: Stage {
                key: "offline".into(),
                group: "offline".into(),
                text: "Disconnected".into(),
                source: "k2ctl".into(),
                since: Utc::now().to_rfc3339(),
                ..Default::default()
            },
            updated_at: Utc::now().to_rfc3339(),
        }
    }
}

#[derive(Debug, Clone, Default)]
pub struct K2CoreSnapshot {
    pub connected: bool,
    pub light_off_s: Option<i64>,
    pub light_value: Option<f64>,
    pub faults: i32,
    pub fault_msg: String,
}

impl K2CoreSnapshot {
    pub fn from_status_json(v: &Value) -> Self {
        let light = v.get("light");
        let light_off_s = light
            .and_then(|l| l.get("idle_off_s"))
            .and_then(|x| x.as_i64());
        let light_value = light.and_then(|l| l.get("value")).and_then(|x| x.as_f64());
        let mut faults = 0i32;
        let mut fault_msg = String::new();
        if let Some(arr) = v.get("faults").and_then(|f| f.as_array()) {
            for item in arr {
                if item
                    .get("acknowledged")
                    .and_then(|b| b.as_bool())
                    .unwrap_or(false)
                {
                    continue;
                }
                faults += 1;
                if fault_msg.is_empty() {
                    if let Some(msg) = item.get("message").and_then(|m| m.as_str()) {
                        fault_msg = msg.to_string();
                    }
                }
            }
        }
        Self {
            connected: true,
            light_off_s,
            light_value,
            faults,
            fault_msg,
        }
    }
}

pub fn apply_k2core_overlay(status: &mut Status, core: &K2CoreSnapshot) {
    status.sources.insert("k2core".into(), core.connected);
    status.sources.insert("cxws".into(), core.connected);
    if !core.connected {
        return;
    }
    status.stage.light_off_s = core.light_off_s;
    status.stage.faults = core.faults;
    if status.stage.fault.is_empty() && !core.fault_msg.is_empty() {
        status.stage.fault = core.fault_msg.clone();
    }
    if let Some(v) = core.light_value {
        let on = v > 0.01;
        status.light = on;
        status.stage.light = on;
    }
}

pub fn build_status(
    prev: &Status,
    sn: &PrinterSnapshot,
    connected: bool,
    catalog: &Arc<Catalog>,
    bays: &Arc<BayStore>,
) -> Status {
    let mut temps = HashMap::new();
    temps.insert(
        "nozzle".into(),
        Temp {
            actual: sn.num("extruder", "temperature"),
            target: sn.num("extruder", "target"),
            max: Some(350.0),
        },
    );
    temps.insert(
        "bed".into(),
        Temp {
            actual: sn.num("heater_bed", "temperature"),
            target: sn.num("heater_bed", "target"),
            max: Some(120.0),
        },
    );

    let chamber_temp = {
        let a = sn.num("temperature_sensor chamber_temp", "temperature");
        if a > 0.0 {
            a
        } else {
            sn.num("heater_generic chamber_heater", "temperature")
        }
    };
    let chamber_heater_target = sn.num("heater_generic chamber_heater", "target");
    let chamber_fan_speed = sn.num("temperature_fan chamber_fan", "speed");
    let chamber_fan_target = sn.num("temperature_fan chamber_fan", "target");
    let heater = if sn.obj("heater_generic chamber_heater").is_some() {
        Some(ChamberHeater {
            name: "chamber_heater".into(),
            temp: sn.num("heater_generic chamber_heater", "temperature"),
            target: chamber_heater_target,
            power: sn.num("heater_generic chamber_heater", "power"),
            max: 65.0,
        })
    } else {
        None
    };

    let min_seen = if chamber_temp > 0.0 && (prev.chamber.min_seen == 0.0 || chamber_temp < prev.chamber.min_seen) {
        chamber_temp
    } else {
        prev.chamber.min_seen
    };
    let max_seen = chamber_temp.max(prev.chamber.max_seen);

    let part_pct = ((sn.num("fan", "speed") * 100.0).round() as i32).clamp(0, 100);
    let aux_pct = ((sn.num("fan_generic auxiliary_cooling_fan", "speed") * 100.0).round() as i32)
        .clamp(0, 100);
    let case_pct = {
        let g = sn.num("fan_generic chamber_fan", "speed");
        let s = if g > 0.0 { g } else { chamber_fan_speed };
        ((s * 100.0).round() as i32).clamp(0, 100)
    };

    let mut fans = prev.fans.clone();
    fans.insert("part".into(), part_pct);
    fans.insert("aux".into(), aux_pct);
    fans.insert("case".into(), case_pct);

    let mut fan_on = prev.fan_on.clone();
    fan_on.insert("part".into(), part_pct > 0);
    fan_on.insert("aux".into(), aux_pct > 0);
    fan_on.insert("case".into(), case_pct > 0);

    let print_state = {
        let s = sn.print_state();
        if s.is_empty() {
            "standby".into()
        } else {
            s
        }
    };
    let klippy_state = sn.klippy_state();
    let filename = sn.filename();
    let progress = (sn.num("virtual_sdcard", "progress") * 100.0).clamp(0.0, 100.0);
    let elapsed_s = sn.num("print_stats", "print_duration") as i64;
    let total_dur = sn.num("print_stats", "total_duration") as i64;
    let info_layer = sn
        .get("print_stats", "info")
        .and_then(|v| v.get("current_layer"))
        .and_then(|v| v.as_i64())
        .unwrap_or(0) as i32;
    let info_total = sn
        .get("print_stats", "info")
        .and_then(|v| v.get("total_layer"))
        .and_then(|v| v.as_i64())
        .unwrap_or(0) as i32;
    let time_left_s = if progress > 1.0 && elapsed_s > 0 {
        (((elapsed_s as f64) * (100.0 - progress)) / progress).round() as i64
    } else {
        0
    };

    let pos_arr = sn
        .get("toolhead", "position")
        .and_then(|v| v.as_array())
        .cloned()
        .unwrap_or_default();
    let position = if pos_arr.len() >= 3 {
        format!(
            "X:{:.2} Y:{:.2} Z:{:.2}",
            pos_arr[0].as_f64().unwrap_or(0.0),
            pos_arr[1].as_f64().unwrap_or(0.0),
            pos_arr[2].as_f64().unwrap_or(0.0)
        )
    } else {
        String::new()
    };

    let cfs_view = CfsView::from_snapshot(sn);
    let active_slot = {
        let a = sn.str("box", "active_slot");
        if a.is_empty() {
            sn.str("box", "cur_slot")
        } else {
            a
        }
    };
    let cfs_status = build_cfs_status(&cfs_view, &active_slot, catalog, bays);

    let light = {
        let v = sn.num("output_pin LED", "value");
        if sn.obj("output_pin LED").is_some() {
            v > 0.0
        } else {
            prev.light
        }
    };

    let nozzle_c = temps.get("nozzle").map(|t| t.actual).unwrap_or(0.0);
    let bed_c = temps.get("bed").map(|t| t.actual).unwrap_or(0.0);
    let nozzle_target = temps.get("nozzle").map(|t| t.target).unwrap_or(0.0);
    let bed_target = temps.get("bed").map(|t| t.target).unwrap_or(0.0);

    let (group, text): (String, String) = if !connected {
        ("offline".into(), "Disconnected".into())
    } else if !klippy_state.is_empty() && klippy_state != "ready" {
        ("klipper".into(), format!("Klipper: {klippy_state}"))
    } else {
        match print_state.as_str() {
            "printing" => ("printing".into(), "Printing".into()),
            "paused" => ("paused".into(), "Paused".into()),
            "complete" => ("complete".into(), "Complete".into()),
            "cancelled" => ("cancelled".into(), "Cancelled".into()),
            "error" => ("error".into(), "Print Error".into()),
            _ => {
                if nozzle_target > 0.0 || bed_target > 0.0 {
                    ("heating".into(), "Heating".into())
                } else if nozzle_c >= 50.0 || bed_c >= 45.0 {
                    ("cooling".into(), "Cooling down".into())
                } else {
                    ("idle".into(), "Ready".into())
                }
            }
        }
    };

    let stage = Stage {
        key: group.clone(),
        group: group.clone(),
        text,
        detail: if !filename.is_empty() {
            filename.rsplit('/').next().unwrap_or(&filename).to_string()
        } else {
            String::new()
        },
        progress,
        step: None,
        steps: None,
        setup: false,
        source: "k2ctl".into(),
        since: if prev.stage.key == group {
            prev.stage.since.clone()
        } else {
            Utc::now().to_rfc3339()
        },
        fault: sn.str("webhooks", "state_message"),
        faults: 0,
        hot: nozzle_c >= 50.0 || bed_c >= 45.0,
        nozzle_c,
        light,
        light_off_s: None,
        prompt: String::new(),
        prompt_wait: None,
    };

    let mut sources = HashMap::new();
    sources.insert("moonraker".into(), connected);
    sources.insert("klipper".into(), klippy_state == "ready");
    sources.insert("cxws".into(), false);
    sources.insert("k2core".into(), false);

    let mut status = Status {
        printer: PrinterInfo {
            hostname: "k2".into(),
            name: "Creality K2".into(),
            model: "Creality K2".into(),
            state: print_state.clone(),
            raw_state: 0,
            connected,
            klipper: klippy_state,
            firmware: env!("CARGO_PKG_VERSION").into(),
        },
        temps,
        chamber: ChamberStatus {
            temp: chamber_temp,
            min_seen,
            max_seen,
            fan_on: chamber_fan_speed > 0.0,
            fan_speed: chamber_fan_speed,
            fan_target: chamber_fan_target,
            fan_enabled: sn.obj("temperature_fan chamber_fan").is_some(),
            heater,
        },
        job: JobStatus {
            file: filename,
            state: print_state,
            progress,
            layer: info_layer,
            total_layers: info_total,
            time_left_s,
            elapsed_s: if elapsed_s > 0 { elapsed_s } else { total_dur },
            started_at: None,
        },
        cfs: cfs_status,
        light,
        fans,
        fan_on,
        fan_ctrl: FanCtrl::default(),
        speed_pct: ((sn.num("gcode_move", "speed_factor") * 100.0).round() as i32).max(1),
        flow_pct: ((sn.num("gcode_move", "extrude_factor") * 100.0).round() as i32).max(1),
        position,
        errors: sn
            .str("print_stats", "message")
            .lines()
            .filter(|l| !l.trim().is_empty())
            .map(ToOwned::to_owned)
            .collect(),
        sources,
        sensors: HashMap::new(),
        device: json!({}),
        stage,
        updated_at: Utc::now().to_rfc3339(),
    };
    status.fan_ctrl = compute_fan_ctrl(&status, catalog, bays, None);
    status
}

fn build_cfs_status(
    view: &CfsView,
    active_slot: &str,
    catalog: &Arc<Catalog>,
    bays: &Arc<BayStore>,
) -> CfsStatus {
    let mut boxes = Vec::new();
    for u in &view.units {
        let box_id = (u.id as i32) - 1;
        let mut slots = Vec::with_capacity(u.slots.len());
        for (idx, s) in u.slots.iter().enumerate() {
            let slot_idx = idx as i32;
            let mut vendor = s.vendor.clone();
            let mut mat_type = s.material_type.clone();
            let mut mat_name = String::new();
            let mut color = s.color.clone();
            let rfid = if s.material_code != "-1" && s.material_code != "None" {
                s.material_code.clone()
            } else {
                String::new()
            };
            let mut min_temp = 0;
            let mut max_temp = 0;
            let mut pressure = 0.0;
            let mut colors = Vec::new();

            if let Some(ov) = bays.get(box_id, slot_idx) {
                if !ov.colors.is_empty() {
                    colors = ov.colors.clone();
                }
                if !ov.profile.is_empty() {
                    if let Some(p) = catalog.get(&ov.profile) {
                        vendor = p.vendor;
                        mat_type = p.material_type;
                        mat_name = p.name;
                        if color.is_empty() {
                            color = p.color;
                        }
                        min_temp = p.min_temp;
                        max_temp = p.max_temp;
                        pressure = p.pressure;
                    } else {
                        mat_name = ov.profile;
                    }
                }
            }
            if !color.is_empty() && !color.starts_with('#') {
                color = format!("#{color}");
            }
            if colors.is_empty() && !color.is_empty() {
                colors.push(color.clone());
            }
            if mat_type.is_empty() && s.loaded {
                mat_type = "PLA".into();
            }
            if mat_name.is_empty() && !mat_type.is_empty() {
                mat_name = mat_type.clone();
            }
            let percent = s
                .remain
                .trim_end_matches('%')
                .parse::<i32>()
                .unwrap_or(if s.loaded { 100 } else { 0 })
                .clamp(0, 100);
            let selected = !active_slot.is_empty() && active_slot.eq_ignore_ascii_case(&s.name);
            slots.push(Slot {
                id: slot_idx,
                label: s.name.clone(),
                vendor,
                material_type: mat_type,
                name: mat_name,
                color,
                colors,
                rfid,
                min_temp,
                max_temp,
                pressure,
                percent,
                selected,
                state: if s.loaded { 1 } else { 0 },
                editable: true,
            });
        }
        boxes.push(BoxView {
            id: box_id,
            name: format!("CFS {}", u.id),
            box_type: 0,
            state: if u.connected { 1 } else { 0 },
            temp: u.temp_c,
            humidity: u.humidity,
            serial: String::new(),
            slots,
        });
    }
    if let Some(r) = &view.rack {
        let has_spool = !r.material_code.is_empty()
            && r.material_code != "-1"
            && r.material_code != "None";
        let mut vendor = r.vendor.clone();
        let mut mat_type = if has_spool { "PLA".to_string() } else { String::new() };
        let mut mat_name = mat_type.clone();
        let mut color = r.color.clone();
        if let Some(ov) = bays.get(4, 0) {
            if !ov.profile.is_empty() {
                if let Some(p) = catalog.get(&ov.profile) {
                    vendor = p.vendor;
                    mat_type = p.material_type;
                    mat_name = p.name;
                    if color.is_empty() {
                        color = p.color;
                    }
                } else {
                    mat_name = ov.profile;
                }
            }
        }
        boxes.push(BoxView {
            id: 4,
            name: "External".into(),
            box_type: 1,
            state: 1,
            temp: 0.0,
            humidity: 0.0,
            serial: String::new(),
            slots: vec![Slot {
                id: 0,
                label: "EXT".into(),
                vendor,
                material_type: mat_type,
                name: mat_name,
                color,
                colors: Vec::new(),
                rfid: if has_spool { r.material_code.clone() } else { String::new() },
                min_temp: 0,
                max_temp: 0,
                pressure: 0.0,
                percent: if has_spool { 100 } else { 0 },
                selected: active_slot.eq_ignore_ascii_case("EXT"),
                state: if has_spool { 1 } else { 0 },
                editable: true,
            }],
        });
    }
    CfsStatus {
        connected: view.present,
        enabled: view.enable != 0,
        boxes,
        tool_map: view.map.clone(),
        active: active_slot.to_string(),
    }
}

pub fn compute_fan_ctrl(
    status: &Status,
    catalog: &Arc<Catalog>,
    bays: &Arc<BayStore>,
    profile_id: Option<&str>,
) -> FanCtrl {
    let fan_state = |key: &str| {
        let pct = *status.fans.get(key).unwrap_or(&0);
        let on = status.fan_on.get(key).copied().unwrap_or(pct > 0);
        Fan {
            on,
            pct: if !on { 0 } else { pct },
        }
    };

    FanCtrl {
        part: fan_state("part"),
        aux: fan_state("aux"),
        chamber: fan_state("case"),
        recommended: recommend_fans(status, catalog, bays, profile_id),
    }
}

pub fn recommend_fans(
    status: &Status,
    catalog: &Arc<Catalog>,
    bays: &Arc<BayStore>,
    profile_id: Option<&str>,
) -> FanRec {
    if let Some(pid) = profile_id {
        if !pid.is_empty() {
            if let Some(prof) = catalog.get(pid) {
                let (part, aux, chamber) = prof.recommended();
                return FanRec {
                    part,
                    aux,
                    chamber,
                    source: format!("{} {}", prof.vendor, prof.name),
                };
            }
        }
    }

    let mut feeding: Option<(i32, &Slot)> = None;
    for b in &status.cfs.boxes {
        for s in &b.slots {
            if s.selected && s.state != 0 {
                feeding = Some((b.id, s));
            }
        }
    }
    if feeding.is_none() {
        for b in &status.cfs.boxes {
            if b.box_type == 1 {
                if let Some(s) = b.slots.first() {
                    if s.state != 0 && !s.material_type.is_empty() {
                        feeding = Some((b.id, s));
                    }
                }
            }
        }
    }

    let Some((box_id, slot)) = feeding else {
        let (part, aux, chamber) = recommended_fans("PLA");
        return FanRec {
            part,
            aux,
            chamber,
            source: "no filament loaded (PLA defaults)".into(),
        };
    };

    let prof = bays
        .get(box_id, slot.id)
        .filter(|o| !o.profile.is_empty())
        .and_then(|o| catalog.get(&o.profile))
        .or_else(|| catalog.find(&slot.vendor, &slot.name));

    if let Some(p) = prof {
        let (part, aux, chamber) = p.recommended();
        FanRec {
            part,
            aux,
            chamber,
            source: format!("{} {} in {}", p.vendor, p.name, slot.label),
        }
    } else {
        let (part, aux, chamber) = recommended_fans(&slot.material_type);
        FanRec {
            part,
            aux,
            chamber,
            source: format!(
                "{} defaults for {} in {}",
                slot.material_type.to_uppercase(),
                slot.name,
                slot.label
            ),
        }
    }
}
