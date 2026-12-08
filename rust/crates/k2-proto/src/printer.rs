use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use std::collections::HashMap;
use std::sync::RwLock;

pub const OBJECTS: &[&str] = &[
    "webhooks",
    "print_stats",
    "virtual_sdcard",
    "pause_resume",
    "idle_timeout",
    "extruder",
    "heater_bed",
    "heater_generic chamber_heater",
    "temperature_sensor chamber_temp",
    "temperature_fan chamber_fan",
    "box",
    "filament_rack",
    "motor_control",
    "filament_switch_sensor filament_sensor",
    "filament_switch_sensor filament_sensor_2",
    "toolhead",
    "gcode_move",
    "display_status",
    "exclude_object",
    "output_pin LED",
    "output_pin fan0",
    "output_pin fan1",
    "output_pin fan2",
    "motion_report",
    "prtouch_v3",
    "heater_fan hotend_fan",
    "fan_feedback",
    "gcode_macro PRINTER_PARAM",
    "gcode_macro SDCARD_PRINT_FILE",
];

pub const HOOK_OBJECT: &str = "gcode_macro SDCARD_PRINT_FILE";

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct PrintStats {
    #[serde(default)]
    pub state: String,
    #[serde(default)]
    pub filename: String,
    #[serde(default)]
    pub total_duration: f64,
    #[serde(default)]
    pub print_duration: f64,
    #[serde(default)]
    pub filament_used: f64,
    #[serde(default)]
    pub message: String,
    #[serde(default)]
    pub power_loss: Option<Value>,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ExtruderState {
    #[serde(default)]
    pub temperature: f64,
    #[serde(default)]
    pub target: f64,
    #[serde(default)]
    pub power: f64,
    #[serde(default)]
    pub can_extrude: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct BedState {
    #[serde(default)]
    pub temperature: f64,
    #[serde(default)]
    pub target: f64,
    #[serde(default)]
    pub power: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct PrinterState {
    pub klippy_state: String,
    pub print_stats: PrintStats,
    pub extruder: ExtruderState,
    pub heater_bed: BedState,
    pub chamber_temp_c: f64,
    pub filament_detected: Option<bool>,
}

#[derive(Debug, Clone, Default)]
pub struct PrinterSnapshot {
    pub objs: HashMap<String, Map<String, Value>>,
}

#[derive(Debug, Default)]
pub struct StateStore {
    inner: RwLock<HashMap<String, Map<String, Value>>>,
}

impl StateStore {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn reset(&self) {
        self.inner.write().unwrap().clear();
    }

    pub fn merge(&self, status: &Map<String, Value>) {
        let mut guard = self.inner.write().unwrap();
        for (name, val) in status {
            let Some(fields) = val.as_object() else {
                continue;
            };
            let cur = guard.entry(name.clone()).or_default();
            for (k, fv) in fields {
                if let (Some(sub), Some(old)) = (fv.as_object(), cur.get(k).and_then(|x| x.as_object())) {
                    let mut merged = old.clone();
                    for (a, b) in sub {
                        merged.insert(a.clone(), b.clone());
                    }
                    cur.insert(k.clone(), Value::Object(merged));
                } else {
                    cur.insert(k.clone(), fv.clone());
                }
            }
        }
    }

    pub fn snapshot(&self) -> PrinterSnapshot {
        PrinterSnapshot {
            objs: self.inner.read().unwrap().clone(),
        }
    }
}

impl PrinterSnapshot {
    pub fn is_empty(&self) -> bool {
        self.objs.is_empty()
    }

    pub fn has(&self, obj: &str) -> bool {
        self.objs.contains_key(obj)
    }

    pub fn obj(&self, obj: &str) -> Option<&Map<String, Value>> {
        self.objs.get(obj)
    }

    pub fn get(&self, obj: &str, field: &str) -> Option<&Value> {
        self.objs.get(obj).and_then(|o| o.get(field))
    }

    pub fn str(&self, obj: &str, field: &str) -> String {
        as_string(self.get(obj, field))
    }

    pub fn num(&self, obj: &str, field: &str) -> f64 {
        as_float(self.get(obj, field)).unwrap_or(0.0)
    }

    pub fn print_state(&self) -> String {
        self.str("print_stats", "state")
    }

    pub fn filename(&self) -> String {
        self.str("print_stats", "filename")
    }

    pub fn klippy_state(&self) -> String {
        self.str("webhooks", "state")
    }

    pub fn active(&self) -> bool {
        matches!(self.print_state().as_str(), "printing" | "paused")
    }

    pub fn heaters(&self) -> HashMap<String, f64> {
        let mut out = HashMap::new();
        for h in ["extruder", "heater_bed", "heater_generic chamber_heater"] {
            if self.has(h) {
                out.insert(h.to_string(), self.num(h, "target"));
            }
        }
        out
    }

    pub fn any_heater_on(&self) -> bool {
        self.heaters().values().any(|&t| t > 0.0)
    }

    pub fn filament_detected(&self) -> Option<bool> {
        self.get("filament_switch_sensor filament_sensor", "filament_detected")
            .and_then(|v| v.as_bool())
    }

    pub fn power_loss_pending(&self) -> bool {
        match self.get("print_stats", "power_loss") {
            Some(Value::Bool(b)) => *b,
            Some(Value::Number(n)) => n.as_f64().unwrap_or(0.0) != 0.0,
            Some(Value::String(s)) => {
                let low = s.trim().to_lowercase();
                !low.is_empty() && low != "0" && low != "false" && low != "none"
            }
            _ => false,
        }
    }

    pub fn to_printer_state(&self) -> PrinterState {
        let chamber_temp_c = if self.has("temperature_sensor chamber_temp") {
            self.num("temperature_sensor chamber_temp", "temperature")
        } else {
            self.num("temperature_fan chamber_fan", "temperature")
        };
        PrinterState {
            klippy_state: self.klippy_state(),
            print_stats: PrintStats {
                state: self.print_state(),
                filename: self.filename(),
                total_duration: self.num("print_stats", "total_duration"),
                print_duration: self.num("print_stats", "print_duration"),
                filament_used: self.num("print_stats", "filament_used"),
                message: self.str("print_stats", "message"),
                power_loss: self.get("print_stats", "power_loss").cloned(),
            },
            extruder: ExtruderState {
                temperature: self.num("extruder", "temperature"),
                target: self.num("extruder", "target"),
                power: self.num("extruder", "power"),
                can_extrude: self
                    .get("extruder", "can_extrude")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false),
            },
            heater_bed: BedState {
                temperature: self.num("heater_bed", "temperature"),
                target: self.num("heater_bed", "target"),
                power: self.num("heater_bed", "power"),
            },
            chamber_temp_c,
            filament_detected: self.filament_detected(),
        }
    }
}

pub fn as_string(v: Option<&Value>) -> String {
    match v {
        None | Some(Value::Null) => String::new(),
        Some(Value::String(s)) => s.clone(),
        Some(Value::Number(n)) => n.to_string(),
        Some(Value::Bool(b)) => b.to_string(),
        Some(other) => other.to_string(),
    }
}

pub fn as_float(v: Option<&Value>) -> Option<f64> {
    match v {
        Some(Value::Number(n)) => n.as_f64(),
        Some(Value::Bool(b)) => Some(if *b { 1.0 } else { 0.0 }),
        Some(Value::String(s)) => s.trim().parse::<f64>().ok(),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn merge_and_query_snapshot() {
        let store = StateStore::new();
        let update: Map<String, Value> = serde_json::from_value(json!({
            "webhooks": {"state": "ready"},
            "print_stats": {"state": "printing", "filename": "base.gcode", "power_loss": 0},
            "extruder": {"temperature": 250.2, "target": 250.0, "can_extrude": true},
            "filament_switch_sensor filament_sensor": {"filament_detected": true}
        }))
        .unwrap();
        store.merge(&update);
        let sn = store.snapshot();
        assert_eq!(sn.klippy_state(), "ready");
        assert!(sn.active());
        assert!(sn.any_heater_on());
        assert_eq!(sn.filament_detected(), Some(true));
        assert!(!sn.power_loss_pending());
    }
}
