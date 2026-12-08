use std::collections::HashMap;
use std::future::Future;
use std::pin::Pin;
use std::time::Duration;

use anyhow::{bail, Result};
use k2_proto::cfs::{tool_slot, CfsView};
use k2_proto::gcodefile::GcodeInfo;
use k2_proto::materials::{classify, flexible, temp_note, CFS_HUMIDITY_WARN};
use serde::Serialize;
use serde_json::{json, Value};

use crate::config::PrintConfig;

pub const STEP_VALIDATE: &str = "validate";
pub const STEP_MATERIAL_CHECK: &str = "material_check";
pub const STEP_POWER_LOSS_CLEAR: &str = "power_loss_clear";
pub const STEP_CFS_ENABLE: &str = "cfs_enable";
pub const STEP_CFS_MAP: &str = "cfs_map";
pub const STEP_LOAD_SLOT: &str = "load_slot";
pub const STEP_CONFLICT_CHECK: &str = "conflict_check";
pub const STEP_LIGHT: &str = "light";
pub const STEP_RESET: &str = "reset";
pub const STEP_HOME_XY: &str = "home_xy";
pub const STEP_Z_REFERENCE: &str = "z_reference";
pub const STEP_PLATFORM_CHECK: &str = "platform_check";
pub const STEP_HEAT: &str = "heat";
pub const STEP_HOME_Z: &str = "home_z";
pub const STEP_NOZZLE_CLEAN: &str = "nozzle_clean";
pub const STEP_WAIT_TEMP: &str = "wait_temp";
pub const STEP_HOME_Z_ACCURATE: &str = "home_z_accurate";
pub const STEP_BED_MESH: &str = "bed_mesh";
pub const STEP_PRESSURE_ADV: &str = "pressure_advance";
pub const STEP_PREPARED: &str = "prepared";
pub const STEP_START: &str = "start";

pub const ALL_STEPS: &[&str] = &[
    STEP_VALIDATE,
    STEP_MATERIAL_CHECK,
    STEP_POWER_LOSS_CLEAR,
    STEP_CFS_ENABLE,
    STEP_CFS_MAP,
    STEP_LOAD_SLOT,
    STEP_CONFLICT_CHECK,
    STEP_LIGHT,
    STEP_RESET,
    STEP_HOME_XY,
    STEP_Z_REFERENCE,
    STEP_PLATFORM_CHECK,
    STEP_HEAT,
    STEP_HOME_Z,
    STEP_NOZZLE_CLEAN,
    STEP_WAIT_TEMP,
    STEP_HOME_Z_ACCURATE,
    STEP_BED_MESH,
    STEP_PRESSURE_ADV,
    STEP_PREPARED,
    STEP_START,
];

pub const HEATERS_OFF: &str = "TURN_OFF_HEATERS";
pub const OP_LOAD_SLOT: &str = "load_slot";

#[derive(Debug, Clone, Serialize)]
pub struct Problem {
    pub step: String,
    pub severity: String,
    pub message: String,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum EndpointCheck {
    None,
    Conflict,
    Platform,
}

#[derive(Debug, Clone, Serialize)]
pub struct Cmd {
    #[serde(skip_serializing_if = "String::is_empty")]
    pub gcode: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub endpoint: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub params: Option<Value>,
    #[serde(skip)]
    pub check: EndpointCheck,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub warn_only: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub op: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub args: Option<Value>,
}

impl Cmd {
    fn gcode(s: impl Into<String>) -> Self {
        Self {
            gcode: s.into(),
            endpoint: String::new(),
            params: None,
            check: EndpointCheck::None,
            warn_only: false,
            op: String::new(),
            args: None,
        }
    }

    fn endpoint(name: impl Into<String>, params: Option<Value>, warn_only: bool, check: EndpointCheck) -> Self {
        Self {
            gcode: String::new(),
            endpoint: name.into(),
            params,
            check,
            warn_only,
            op: String::new(),
            args: None,
        }
    }

    fn op(name: impl Into<String>, args: Value) -> Self {
        Self {
            gcode: String::new(),
            endpoint: String::new(),
            params: None,
            check: EndpointCheck::None,
            warn_only: false,
            op: name.into(),
            args: Some(args),
        }
    }

    pub fn label(&self) -> &str {
        if !self.gcode.is_empty() {
            &self.gcode
        } else if !self.op.is_empty() {
            &self.op
        } else {
            &self.endpoint
        }
    }
}

#[derive(Debug, Clone, Serialize)]
pub struct Step {
    pub name: String,
    pub cmds: Vec<Cmd>,
    pub moves: bool,
}

#[derive(Debug, Clone, Serialize)]
pub struct Plan {
    pub filename: String,
    pub mode: String,
    pub use_cfs: bool,
    pub steps: Vec<Step>,
    pub problems: Vec<Problem>,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub load_slot: String,
    pub notes: Vec<String>,
}

impl Plan {
    pub fn blocked(&self) -> bool {
        self.problems.iter().any(|p| p.severity == "error")
    }

    pub fn step_names(&self) -> Vec<String> {
        self.steps.iter().map(|s| s.name.clone()).collect()
    }
}

pub struct Input<'a> {
    pub filename: &'a str,
    pub file: &'a GcodeInfo,
    pub cfs: &'a CfsView,
    pub slot_map: &'a HashMap<String, String>,
    pub cfg: &'a PrintConfig,
    pub skip: &'a [String],
    pub start_cmd: &'a str,
    pub observe: bool,
    pub power_loss: f64,
    pub power_loss_known: bool,
}

impl<'a> Input<'a> {
    fn skipped(&self, step: &str) -> bool {
        self.cfg.skip.iter().any(|s| s == step) || self.skip.iter().any(|s| s == step)
    }
}

pub fn build(input: &Input<'_>) -> Result<Plan> {
    if !input.observe && input.filename.contains(['\'', '"', '\n', '\r']) {
        bail!(
            "file name {:?} has quotes or line breaks, rename it",
            input.filename
        );
    }

    let mut plan = Plan {
        filename: input.filename.to_string(),
        mode: input.cfg.mode.clone(),
        use_cfs: false,
        steps: Vec::new(),
        problems: Vec::new(),
        load_slot: String::new(),
        notes: Vec::new(),
    };

    validate(input, &mut plan.problems);
    plan.use_cfs = use_cfs(input, &mut plan.problems);
    let (mapping, map_notes) = material_check(input, plan.use_cfs, &mut plan.problems);
    plan.notes.extend(map_notes);
    cfs_contents(input, &mut plan.problems);
    if plan.use_cfs {
        plan.load_slot = first_slot(input);
    }

    if input.observe {
        return Ok(plan);
    }

    let f = input.file;
    let stock = input.cfg.mode == "stock";
    let mut raw_steps = Vec::new();

    if input.power_loss_known && input.power_loss == 0.0 {
        plan.notes.push(format!(
            "{STEP_POWER_LOSS_CLEAR} left out: print_stats.power_loss is 0, nothing to clear"
        ));
    } else if input.power_loss_known {
        raw_steps.push(Step {
            name: STEP_POWER_LOSS_CLEAR.into(),
            moves: false,
            cmds: vec![Cmd::endpoint(
                "pause_resume/cancel_continue_print",
                None,
                false,
                EndpointCheck::None,
            )],
        });
    } else {
        raw_steps.push(Step {
            name: STEP_POWER_LOSS_CLEAR.into(),
            moves: false,
            cmds: vec![Cmd::endpoint(
                "pause_resume/cancel_continue_print",
                None,
                true,
                EndpointCheck::None,
            )],
        });
    }

    if plan.use_cfs {
        raw_steps.push(Step {
            name: STEP_CFS_ENABLE.into(),
            moves: false,
            cmds: vec![Cmd::gcode("BOX_ENABLE_CFS_PRINT ENABLE=1")],
        });
        let map_cmds: Vec<Cmd> = mapping
            .iter()
            .map(|(l, p)| Cmd::gcode(format!("BOX_MODIFY_TN {l}={p}")))
            .collect();
        if !map_cmds.is_empty() {
            raw_steps.push(Step {
                name: STEP_CFS_MAP.into(),
                moves: false,
                cmds: map_cmds,
            });
        } else {
            plan.notes.push(format!(
                "{STEP_CFS_MAP} left out: every tool the job uses already maps where it should in the box map"
            ));
        }

        let loading = !plan.load_slot.is_empty() && !input.skipped(STEP_LOAD_SLOT);
        if !plan.load_slot.is_empty() {
            let first_t = first_tool(f);
            let file_loads_tool = f.first_tool >= 0 && (f.first_tool as usize) == first_t && !f.extrude_before_tool;
            raw_steps.push(Step {
                name: STEP_LOAD_SLOT.into(),
                moves: true,
                cmds: vec![Cmd::op(
                    OP_LOAD_SLOT,
                    json!({
                        "slot": plan.load_slot,
                        "file_loads_tool": file_loads_tool,
                    }),
                )],
            });
            plan.notes.push(format!(
                "{STEP_LOAD_SLOT}: first extrusion uses {} ({})",
                plan.load_slot,
                first_tool_text(f)
            ));
        }
        if loading {
            plan.notes.push(format!(
                "{STEP_CONFLICT_CHECK} left out: load_slot leaves filament in the toolhead"
            ));
        } else {
            raw_steps.push(Step {
                name: STEP_CONFLICT_CHECK.into(),
                moves: false,
                cmds: vec![Cmd::endpoint(
                    "filament_conflict_check",
                    Some(json!({"printing_method": "cfs"})),
                    false,
                    EndpointCheck::Conflict,
                )],
            });
        }
    } else if input.cfs.present {
        raw_steps.push(Step {
            name: STEP_CFS_ENABLE.into(),
            moves: false,
            cmds: vec![Cmd::gcode("BOX_ENABLE_CFS_PRINT ENABLE=0")],
        });
        plan.notes
            .push("CFS steps left out: this job prints from the external spool holder".into());
    }

    raw_steps.push(Step {
        name: STEP_LIGHT.into(),
        moves: false,
        cmds: vec![Cmd::gcode("SET_PIN PIN=LED VALUE=1")],
    });
    raw_steps.push(Step {
        name: STEP_RESET.into(),
        moves: false,
        cmds: vec![
            Cmd::gcode("WAIT_TEMP_END"),
            Cmd::gcode("M220 S100 SAVE1"),
            Cmd::gcode("M221 S100 SAVE1"),
            Cmd::gcode("M106 S0"),
        ],
    });

    if stock {
        let et = f.extruder_temp;
        let bt = f.bed_temp;
        let temps = format!("EXTRUDER_TEMP={et:.0} BED_TEMP={bt:.0}");
        raw_steps.push(Step {
            name: STEP_HOME_XY.into(),
            moves: true,
            cmds: vec![Cmd::gcode("G28 X Y")],
        });
        raw_steps.push(Step {
            name: STEP_PLATFORM_CHECK.into(),
            moves: false,
            cmds: vec![Cmd::endpoint(
                "platform_board_state_get",
                None,
                true,
                EndpointCheck::Platform,
            )],
        });
        raw_steps.push(Step {
            name: STEP_HEAT.into(),
            moves: true,
            cmds: vec![
                Cmd::gcode("SET_CHAMBER_FAN"),
                Cmd::gcode("M104 S140"),
                Cmd::gcode(format!("M140 S{bt:.0}")),
                Cmd::gcode(format!("PRINT_TEMP_SET {temps}")),
            ],
        });
        raw_steps.push(Step {
            name: STEP_HOME_Z.into(),
            moves: true,
            cmds: vec![Cmd::gcode("G28 Z")],
        });
        raw_steps.push(Step {
            name: STEP_NOZZLE_CLEAN.into(),
            moves: true,
            cmds: vec![Cmd::gcode("NOZZLE_CLEAR")],
        });
        raw_steps.push(Step {
            name: STEP_WAIT_TEMP.into(),
            moves: true,
            cmds: vec![Cmd::gcode(format!("PRINT_TEMP_SET {temps} WAIT_TEMP=1"))],
        });
        raw_steps.push(Step {
            name: STEP_HOME_Z_ACCURATE.into(),
            moves: true,
            cmds: vec![Cmd::gcode("NEXT_HOMEZ_NACCU"), Cmd::gcode("G28 Z")],
        });
        if input.cfg.bed_mesh {
            raw_steps.push(Step {
                name: STEP_BED_MESH.into(),
                moves: true,
                cmds: vec![Cmd::gcode(format!(
                    "BED_MESH_CALIBRATE GCODE_FILE='{}'",
                    input.filename
                ))],
            });
        }
        if let Some(pa) = pa_for(input) {
            raw_steps.push(Step {
                name: STEP_PRESSURE_ADV.into(),
                moves: false,
                cmds: vec![
                    Cmd::gcode("M221 S100"),
                    Cmd::gcode(format!("SET_PRESSURE_ADVANCE ADVANCE={:.3}", pa.advance)),
                    Cmd::gcode(format!(
                        "SET_PRESSURE_ADVANCE SMOOTH_TIME={:.3}",
                        pa.smooth_time
                    )),
                ],
            });
        }
        raw_steps.push(Step {
            name: STEP_PREPARED.into(),
            moves: false,
            cmds: vec![Cmd::gcode("PRINT_PREPARED")],
        });
    }

    let start_cmd = if input.start_cmd.is_empty() {
        "SDCARD_PRINT_FILE"
    } else {
        input.start_cmd
    };
    raw_steps.push(Step {
        name: STEP_START.into(),
        moves: true,
        cmds: vec![Cmd::gcode(format!(
            "{start_cmd} FILENAME='{}'",
            input.filename
        ))],
    });

    for step in raw_steps {
        if step.name != STEP_START && input.skipped(&step.name) {
            plan.notes
                .push(format!("{} left out: in the skip list", step.name));
            continue;
        }
        plan.steps.push(step);
    }

    Ok(plan)
}

fn add_problem(
    input: &Input<'_>,
    problems: &mut Vec<Problem>,
    step: &str,
    severity: &str,
    msg: String,
) {
    if input.skipped(step) {
        return;
    }
    problems.push(Problem {
        step: step.to_string(),
        severity: severity.to_string(),
        message: msg,
    });
}

fn validate(input: &Input<'_>, problems: &mut Vec<Problem>) {
    let f = input.file;
    let c = input.cfg;
    if !c.model_match.is_empty() {
        if f.printer_model.is_empty() {
            add_problem(
                input,
                problems,
                STEP_VALIDATE,
                "warning",
                "The file does not say which printer it was sliced for.".into(),
            );
        } else if !contains_any(&f.printer_model, &c.model_match) {
            add_problem(
                input,
                problems,
                STEP_VALIDATE,
                "error",
                format!("The file was sliced for {:?}, not this printer.", f.printer_model),
            );
        }
    }
    if c.nozzle_diameter > 0.0
        && f.nozzle_diameter > 0.0
        && (c.nozzle_diameter - f.nozzle_diameter).abs() > 0.01
    {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "error",
            format!(
                "The file is for a {:.2} mm nozzle, the printer has {:.2} mm.",
                f.nozzle_diameter, c.nozzle_diameter
            ),
        );
    }
    if c.max_height_mm > 0.0 && f.max_z > c.max_height_mm {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "error",
            format!(
                "File max Z {:.1} mm is above the {:.1} mm limit.",
                f.max_z, c.max_height_mm
            ),
        );
    }
    if c.max_extruder_c > 0.0 && f.max_extruder_seen > c.max_extruder_c {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "error",
            format!(
                "The file sets the nozzle to {:.0} C, above the {:.0} C limit.",
                f.max_extruder_seen, c.max_extruder_c
            ),
        );
    }
    if c.max_bed_c > 0.0 && f.max_bed_seen > c.max_bed_c {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "error",
            format!(
                "The file sets the bed to {:.0} C, above the {:.0} C limit.",
                f.max_bed_seen, c.max_bed_c
            ),
        );
    }
    if c.max_chamber_c > 0.0 && f.max_chamber_seen > c.max_chamber_c {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "error",
            format!(
                "The file sets the chamber to {:.0} C, above the {:.0} C limit.",
                f.max_chamber_seen, c.max_chamber_c
            ),
        );
    }
    if f.has_start_print && !f.start_print_has_temps {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "error",
            "START_PRINT in the file has no EXTRUDER_TEMP and BED_TEMP. The stock macro fails without them.".into(),
        );
    }
    if !f.home_before_move {
        let sev = if c.mode == "stock" || !c.require_start_print {
            "warning"
        } else {
            "error"
        };
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            sev,
            "The file moves before any START_PRINT or G28, so homing and the Z reference are not guaranteed.".into(),
        );
    }
    if f.tools_used.is_empty() && f.filament_types.len() > 1 {
        add_problem(
            input,
            problems,
            STEP_VALIDATE,
            "warning",
            "The file lists several filaments but has no tool changes.".into(),
        );
    }
    for t in tools_or_first(f) {
        if let Some(ft) = f.filament_types.get(t) {
            if let Some(note) = temp_note(ft, f.extruder_temp) {
                if !note.is_empty() {
                    add_problem(
                        input,
                        problems,
                        STEP_VALIDATE,
                        "warning",
                        format!("T{t}: {note}."),
                    );
                }
            }
        }
    }
}

fn tools_or_first(f: &GcodeInfo) -> Vec<usize> {
    if !f.tools_used.is_empty() {
        f.tools_used.clone()
    } else if !f.filament_types.is_empty() {
        vec![0]
    } else {
        vec![]
    }
}

fn flexible_tools(f: &GcodeInfo) -> Vec<usize> {
    tools_or_first(f)
        .into_iter()
        .filter(|&t| {
            f.filament_types
                .get(t)
                .map(|ft| flexible(ft))
                .unwrap_or(false)
        })
        .collect()
}

fn use_cfs(input: &Input<'_>, problems: &mut Vec<Problem>) -> bool {
    let multi = input.file.tools_used.len() > 1;
    let flex = flexible_tools(input.file);
    let flex_name = flex
        .first()
        .and_then(|&t| input.file.filament_types.get(t as usize))
        .cloned()
        .unwrap_or_default();

    match input.cfg.cfs.as_str() {
        "off" => {
            if multi {
                add_problem(
                    input,
                    problems,
                    STEP_MATERIAL_CHECK,
                    "error",
                    format!(
                        "The file uses {} tools but the CFS is turned off in core.json.",
                        input.file.tools_used.len()
                    ),
                );
            }
            if !input.file.tools_used.is_empty() && !multi {
                add_problem(
                    input,
                    problems,
                    STEP_MATERIAL_CHECK,
                    "warning",
                    "Rack job with a tool command: the tool line may still go to the CFS.".into(),
                );
            }
            false
        }
        "on" => {
            if !input.cfs.present {
                add_problem(
                    input,
                    problems,
                    STEP_CFS_ENABLE,
                    "error",
                    "The CFS is required by core.json but is not connected.".into(),
                );
            }
            if let Some(&t0) = flex.first() {
                add_problem(
                    input,
                    problems,
                    STEP_MATERIAL_CHECK,
                    "error",
                    format!("T{t0} is {flex_name}: the K2 CFS cannot feed flexible filament, and core.json forces the CFS."),
                );
            }
            true
        }
        _ => {
            if let Some(&t0) = flex.first() {
                if multi {
                    add_problem(
                        input,
                        problems,
                        STEP_MATERIAL_CHECK,
                        "error",
                        format!(
                            "The file uses {} tools and T{t0} is {flex_name}: the K2 CFS cannot feed flexible filament, and a rack job has one spool.",
                            input.file.tools_used.len()
                        ),
                    );
                } else {
                    add_problem(
                        input,
                        problems,
                        STEP_MATERIAL_CHECK,
                        "warning",
                        format!(
                            "T{t0} is {flex_name}: flexible filament is not supported by the K2 CFS, so this job prints from the external spool holder and the CFS is switched off for it."
                        ),
                    );
                }
                return false;
            }
            if input.cfs.present {
                true
            } else {
                if multi {
                    add_problem(
                        input,
                        problems,
                        STEP_MATERIAL_CHECK,
                        "error",
                        format!(
                            "The file uses {} tools but no CFS is connected.",
                            input.file.tools_used.len()
                        ),
                    );
                }
                false
            }
        }
    }
}

fn cfs_contents(input: &Input<'_>, problems: &mut Vec<Problem>) {
    if !input.cfs.present {
        return;
    }
    for u in &input.cfs.units {
        if !u.connected {
            continue;
        }
        for sl in &u.slots {
            if sl.loaded && flexible(&sl.material_type) {
                add_problem(
                    input,
                    problems,
                    STEP_MATERIAL_CHECK,
                    "warning",
                    format!(
                        "CFS bay {} holds {}: flexible filament is not supported by the K2 CFS and will bind in the hub if fed.",
                        sl.name, sl.material_type
                    ),
                );
            }
        }
    }
}

fn cfs_tools(f: &GcodeInfo) -> Vec<usize> {
    if !f.tools_used.is_empty() {
        f.tools_used.clone()
    } else {
        vec![0]
    }
}

fn first_tool(f: &GcodeInfo) -> usize {
    if f.tools_used.is_empty() {
        return 0;
    }
    if f.first_tool >= 0 && f.tools_used.contains(&(f.first_tool as usize)) {
        f.first_tool as usize
    } else {
        f.tools_used[0]
    }
}

fn first_tool_text(f: &GcodeInfo) -> String {
    if f.tools_used.is_empty() {
        "the file has no T<n>, so T0".into()
    } else {
        format!("the file's first tool T{}", first_tool(f))
    }
}

fn first_slot(input: &Input<'_>) -> String {
    let Ok(logical) = tool_slot(first_tool(input.file)) else {
        return String::new();
    };
    if let Some(p) = input.slot_map.get(&logical) {
        return p.clone();
    }
    input.cfs.mapped(&logical)
}

fn material_check(
    input: &Input<'_>,
    use_cfs: bool,
    problems: &mut Vec<Problem>,
) -> (Vec<(String, String)>, Vec<String>) {
    if !use_cfs {
        return (vec![], vec![]);
    }
    let mut notes = Vec::new();
    let sev = if input.cfg.allow_material_mismatch {
        "warning"
    } else {
        "error"
    };
    let mut pairs = Vec::new();
    let mut seen_phys: HashMap<String, String> = HashMap::new();

    for t in cfs_tools(input.file) {
        let logical = match tool_slot(t) {
            Ok(l) => l,
            Err(e) => {
                add_problem(input, problems, STEP_MATERIAL_CHECK, "error", format!("{e}."));
                continue;
            }
        };
        let phys = input
            .slot_map
            .get(&logical)
            .cloned()
            .unwrap_or_else(|| logical.clone());
        if let Some(other) = seen_phys.get(&phys) {
            add_problem(
                input,
                problems,
                STEP_CFS_MAP,
                "warning",
                format!("T{t} and {other} both use slot {phys}."),
            );
        }
        seen_phys.insert(phys.clone(), format!("T{t}"));

        if input.cfs.mapped(&logical) != phys {
            pairs.push((logical.clone(), phys.clone()));
        } else if input.slot_map.contains_key(&logical) {
            notes.push(format!(
                "cfs_map: T{t} ({logical}) already maps to {phys} in the box map, no BOX_MODIFY_TN needed"
            ));
        }

        let Some((unit, slot)) = input.cfs.slot(&phys) else {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                "error",
                format!("T{t} is mapped to {phys}, but that CFS unit is not connected."),
            );
            continue;
        };
        if !unit.connected {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                "error",
                format!("T{t} is mapped to {phys}, but that CFS unit is not connected."),
            );
            continue;
        }
        if !slot.loaded {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                "error",
                format!("T{t} is mapped to {phys}, which has no filament."),
            );
            continue;
        }

        let want = input
            .file
            .filament_types
            .get(t as usize)
            .map(|s| s.as_str())
            .unwrap_or("");
        let have = slot.material_type.as_str();

        if flexible(have) {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                "error",
                format!(
                    "T{t} is mapped to {phys}, which holds {have}: the K2 CFS cannot feed flexible filament. Move that spool to the external spool holder."
                ),
            );
        } else if want.is_empty() {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                "warning",
                format!("The file has no filament type for T{t}."),
            );
        } else if have.is_empty() {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                "warning",
                format!(
                    "Slot {phys} material type is unknown (code {}), file wants {want}.",
                    slot.material_code
                ),
            );
        } else if !same_material(want, have) {
            add_problem(
                input,
                problems,
                STEP_MATERIAL_CHECK,
                sev,
                format!("T{t} wants {want} but slot {phys} holds {have}."),
            );
        }

        if let Some(fam) = classify(want) {
            if fam.hygroscopic && unit.humidity > CFS_HUMIDITY_WARN {
                add_problem(
                    input,
                    problems,
                    STEP_MATERIAL_CHECK,
                    "warning",
                    format!(
                        "T{t} wants {want}, which absorbs water, and CFS {} reads {:.0}% humidity.",
                        unit.id, unit.humidity
                    ),
                );
            }
        }
    }

    (pairs, notes)
}

pub fn same_material(want: &str, have: &str) -> bool {
    let w = want.trim().to_ascii_uppercase();
    let h = have.trim().to_ascii_uppercase();
    if w == h {
        return true;
    }
    for tok in h.split(|c: char| c == ' ' || c == '_') {
        if !tok.is_empty() && tok == w {
            return true;
        }
    }
    for tok in w.split(|c: char| c == ' ' || c == '_') {
        if !tok.is_empty() && tok == h {
            return true;
        }
    }
    false
}

pub fn check_endpoint(check: EndpointCheck, res: &Value) -> Result<()> {
    match check {
        EndpointCheck::None => Ok(()),
        EndpointCheck::Conflict => {
            let mut bad = Vec::new();
            for k in ["conflict", "extruder", "five_way"] {
                if res.get(k).and_then(|v| v.as_bool()) == Some(true) {
                    bad.push(k);
                }
            }
            if !bad.is_empty() {
                bail!(
                    "Klipper reports a filament conflict ({}). Check the CFS and the toolhead filament",
                    bad.join(", ")
                );
            }
            Ok(())
        }
        EndpointCheck::Platform => {
            for k in ["platform_det_status", "platform_board_status"] {
                if res.get(k).is_none() {
                    bail!("platform_board_state_get has no {k}");
                }
            }
            Ok(())
        }
    }
}

fn pa_for(input: &Input<'_>) -> Option<crate::config::PA> {
    if input.cfg.pressure_advance.is_empty() {
        return None;
    }
    let t = input.file.tools_used.first().copied().unwrap_or(0);
    let ft = input.file.filament_types.get(t as usize)?;
    input
        .cfg
        .pressure_advance
        .get(&ft.to_ascii_uppercase())
        .cloned()
}

fn contains_any(s: &str, subs: &[String]) -> bool {
    let up = s.to_ascii_uppercase();
    subs.iter()
        .any(|sub| !sub.is_empty() && up.contains(&sub.to_ascii_uppercase()))
}

pub type ExecFuture<'a, T> = Pin<Box<dyn Future<Output = Result<T>> + Send + 'a>>;

pub trait PrepExec: Send + Sync {
    fn script<'a>(&'a self, gcode: &'a str) -> ExecFuture<'a, ()>;
    fn endpoint<'a>(&'a self, method: &'a str, params: Option<Value>) -> ExecFuture<'a, Value>;
    fn op<'a>(&'a self, op: &'a str, args: Option<Value>) -> ExecFuture<'a, ()>;
}

pub async fn run_plan<E: PrepExec, F>(
    exec: &E,
    plan: &Plan,
    step_timeout: Duration,
    cancel_rx: &mut tokio::sync::watch::Receiver<bool>,
    mut on_step: F,
) -> Result<()>
where
    F: FnMut(&str, &str),
{
    for step in &plan.steps {
        if *cancel_rx.borrow() {
            on_step(&step.name, "aborted");
            bail!("cancelled by k2core_print_cancel");
        }
        on_step(&step.name, "running");
        let res = tokio::select! {
            r = tokio::time::timeout(step_timeout, run_step(exec, step)) => {
                match r {
                    Ok(inner) => inner,
                    Err(_) => Err(anyhow::anyhow!("step {} timed out", step.name)),
                }
            }
            _ = cancel_rx.changed() => {
                Err(anyhow::anyhow!("cancelled by k2core_print_cancel"))
            }
        };
        if let Err(e) = res {
            if *cancel_rx.borrow() {
                on_step(&step.name, "aborted");
            } else {
                on_step(&step.name, "failed");
            }
            return Err(e);
        }
        on_step(&step.name, "done");
    }
    Ok(())
}

async fn run_step<E: PrepExec>(exec: &E, step: &Step) -> Result<()> {
    for cmd in &step.cmds {
        if !cmd.gcode.is_empty() {
            exec.script(&cmd.gcode)
                .await
                .map_err(|e| anyhow::anyhow!("step {} ({}): {e}", step.name, cmd.gcode))?;
        } else if !cmd.op.is_empty() {
            exec.op(&cmd.op, cmd.args.clone())
                .await
                .map_err(|e| anyhow::anyhow!("step {} ({}): {e}", step.name, cmd.op))?;
        } else {
            let res = exec.endpoint(&cmd.endpoint, cmd.params.clone()).await;
            let checked = match res {
                Ok(v) => check_endpoint(cmd.check, &v),
                Err(e) => Err(e),
            };
            if let Err(e) = checked {
                if cmd.warn_only {
                    tracing::warn!("prep warning ({}): {e}", cmd.endpoint);
                    continue;
                }
                bail!("step {} ({}): {e}", step.name, cmd.endpoint);
            }
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use k2_proto::cfs::{CfsSlot, CfsUnit};

    #[test]
    fn prep_blocks_tpu_when_cfs_forced_and_routes_to_rack_in_auto() {
        let mut info = GcodeInfo::default();
        info.filament_types = vec!["TPU".into()];
        info.extruder_temp = 230.0;
        info.bed_temp = 50.0;
        info.home_before_move = true;
        info.has_start_print = true;
        info.start_print_has_temps = true;

        let cfs = CfsView {
            present: true,
            enable: 1,
            auto_refill: 0,
            map: HashMap::new(),
            rack: None,
            units: vec![CfsUnit {
                id: 1,
                connected: true,
                temp_c: 25.0,
                humidity: 20.0,
                slots: vec![CfsSlot {
                    name: "T1A".into(),
                    slot: "A".into(),
                    loaded: true,
                    material_type: "PLA".into(),
                    material_code: "001".into(),
                    color: "#ffffff".into(),
                    vendor: "Generic".into(),
                    remain: "100".into(),
                }],
            }],
        };

        let mut cfg = PrintConfig::default();
        cfg.cfs = "auto".into();
        let slot_map = HashMap::new();
        let inp_auto = Input {
            filename: "tpu.gcode",
            file: &info,
            cfs: &cfs,
            slot_map: &slot_map,
            cfg: &cfg,
            skip: &[],
            start_cmd: "SDCARD_PRINT_FILE",
            observe: false,
            power_loss: 0.0,
            power_loss_known: true,
        };
        let p_auto = build(&inp_auto).unwrap();
        assert!(!p_auto.use_cfs);
        assert!(!p_auto.blocked());

        let mut cfg_on = cfg.clone();
        cfg_on.cfs = "on".into();
        let inp_on = Input {
            cfg: &cfg_on,
            ..inp_auto
        };
        let p_on = build(&inp_on).unwrap();
        assert!(p_on.blocked());
    }
}
