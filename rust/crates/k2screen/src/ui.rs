use serde::{Deserialize, Serialize};

use crate::fb::{Canvas, Color, Rect};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Tab {
    Home,
    Temps,
    Controls,
    Cfs,
    Files,
    Ota,
}

impl Tab {
    pub const ALL: [Tab; 6] = [
        Tab::Home,
        Tab::Temps,
        Tab::Controls,
        Tab::Cfs,
        Tab::Files,
        Tab::Ota,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Tab::Home => "HOME",
            Tab::Temps => "TEMP",
            Tab::Controls => "CTRL",
            Tab::Cfs => "CFS",
            Tab::Files => "FILE",
            Tab::Ota => "OTA",
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ScreenState {
    pub printer_state: String,
    pub filename: String,
    pub progress_pct: f64,
    pub nozzle_c: f64,
    pub nozzle_target: f64,
    pub bed_c: f64,
    pub bed_target: f64,
    pub chamber_c: f64,
    pub light_on: bool,
    pub part_fan_pct: i32,
    pub aux_fan_pct: i32,
    pub chamber_fan_pct: i32,
    pub ota_version: String,
    pub ota_slot: String,
    pub ota_available: Option<String>,
    pub ota_phase: String,
    pub ota_error: Option<String>,
    pub cfs_slots: Vec<String>,
    pub files: Vec<String>,
    pub notice: String,
}

impl ScreenState {
    pub fn is_printing(&self) -> bool {
        let s = self.printer_state.to_ascii_lowercase();
        s == "printing" || s == "paused"
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Action {
    SwitchTab(Tab),
    TogglePauseResume,
    CancelPrint,
    ToggleLight,
    PresetPlaTemp,
    PresetPetgTemp,
    CooldownTemp,
    TogglePartFan,
    StartFirstFile,
    OtaCheck,
    OtaApply,
    OtaRollback,
}

#[derive(Debug, Clone)]
pub struct Button {
    pub rect: Rect,
    pub label: String,
    pub action: Action,
    pub enabled: bool,
    pub accent: Color,
}

const BG: Color = Color::rgb(16, 18, 24);
const CARD: Color = Color::rgb(28, 32, 42);
const TEXT: Color = Color::rgb(240, 244, 248);
const MUTED: Color = Color::rgb(156, 163, 175);
const ACCENT: Color = Color::rgb(59, 130, 246);
const GOOD: Color = Color::rgb(34, 197, 94);
const WARN: Color = Color::rgb(245, 158, 11);
const DANGER: Color = Color::rgb(220, 38, 38);
const DISABLED: Color = Color::rgb(64, 70, 84);

pub fn layout_and_render(canvas: &mut Canvas, tab: Tab, st: &ScreenState) -> Vec<Button> {
    canvas.clear(BG);
    let w = canvas.width;
    let h = canvas.height;
    let mut buttons = Vec::new();

    // Header
    canvas.fill_rect(Rect::new(0, 0, w, 64), CARD);
    canvas.draw_text(16, 14, "OPENK2", TEXT, 3);
    let state_label = if st.printer_state.is_empty() {
        "OFFLINE"
    } else {
        &st.printer_state
    };
    let state_color = if st.is_printing() { GOOD } else { ACCENT };
    canvas.draw_text(w - 150, 22, state_label, state_color, 2);

    // Content area
    match tab {
        Tab::Home => {
            canvas.fill_rect(Rect::new(16, 80, w - 32, 160), CARD);
            let file_txt = if st.filename.is_empty() {
                "NO ACTIVE FILE".into()
            } else {
                st.filename.rsplit('/').next().unwrap_or(&st.filename).to_string()
            };
            canvas.draw_text(28, 96, &file_txt, TEXT, 2);
            canvas.draw_text(
                28,
                132,
                &format!("PROGRESS: {:.1}%", st.progress_pct),
                MUTED,
                2,
            );
            canvas.progress_bar(
                Rect::new(28, 164, w - 56, 26),
                st.progress_pct,
                BG,
                GOOD,
            );
            canvas.fill_rect(Rect::new(16, 256, w - 32, 140), CARD);
            canvas.draw_text(
                28,
                274,
                &format!("NOZZLE: {:.0}C / {:.0}C", st.nozzle_c, st.nozzle_target),
                TEXT,
                2,
            );
            canvas.draw_text(
                28,
                312,
                &format!("BED:    {:.0}C / {:.0}C", st.bed_c, st.bed_target),
                TEXT,
                2,
            );
            canvas.draw_text(28, 350, &format!("CHAMBER:{:.0}C", st.chamber_c), MUTED, 2);

            buttons.push(Button {
                rect: Rect::new(16, 420, (w - 48) / 2, 72),
                label: if st.printer_state.eq_ignore_ascii_case("paused") {
                    "RESUME".into()
                } else {
                    "PAUSE".into()
                },
                action: Action::TogglePauseResume,
                enabled: st.is_printing(),
                accent: WARN,
            });
            buttons.push(Button {
                rect: Rect::new(32 + (w - 48) / 2, 420, (w - 48) / 2, 72),
                label: if st.light_on { "LIGHT OFF".into() } else { "LIGHT ON".into() },
                action: Action::ToggleLight,
                enabled: true,
                accent: ACCENT,
            });
        }
        Tab::Temps => {
            canvas.fill_rect(Rect::new(16, 80, w - 32, 180), CARD);
            canvas.draw_text(
                28,
                100,
                &format!("NOZZLE {:.1}C -> {:.0}C", st.nozzle_c, st.nozzle_target),
                TEXT,
                2,
            );
            canvas.draw_text(
                28,
                148,
                &format!("BED    {:.1}C -> {:.0}C", st.bed_c, st.bed_target),
                TEXT,
                2,
            );
            buttons.push(Button {
                rect: Rect::new(16, 280, w - 32, 72),
                label: "PREHEAT PLA (210/60)".into(),
                action: Action::PresetPlaTemp,
                enabled: true,
                accent: ACCENT,
            });
            buttons.push(Button {
                rect: Rect::new(16, 368, w - 32, 72),
                label: "PREHEAT PETG (250/75)".into(),
                action: Action::PresetPetgTemp,
                enabled: true,
                accent: WARN,
            });
            buttons.push(Button {
                rect: Rect::new(16, 456, w - 32, 72),
                label: "COOLDOWN (0/0)".into(),
                action: Action::CooldownTemp,
                enabled: true,
                accent: DANGER,
            });
        }
        Tab::Controls => {
            canvas.fill_rect(Rect::new(16, 80, w - 32, 140), CARD);
            canvas.draw_text(28, 102, &format!("PART FAN: {}%", st.part_fan_pct), TEXT, 2);
            canvas.draw_text(28, 138, &format!("AUX FAN:  {}%", st.aux_fan_pct), TEXT, 2);
            canvas.draw_text(
                28,
                174,
                &format!("CHAMBER:  {}%", st.chamber_fan_pct),
                TEXT,
                2,
            );
            buttons.push(Button {
                rect: Rect::new(16, 240, w - 32, 72),
                label: if st.light_on { "LED OFF".into() } else { "LED ON".into() },
                action: Action::ToggleLight,
                enabled: true,
                accent: ACCENT,
            });
            buttons.push(Button {
                rect: Rect::new(16, 328, w - 32, 72),
                label: "TOGGLE PART FAN".into(),
                action: Action::TogglePartFan,
                enabled: true,
                accent: GOOD,
            });
            buttons.push(Button {
                rect: Rect::new(16, 416, w - 32, 72),
                label: "CANCEL PRINT".into(),
                action: Action::CancelPrint,
                enabled: st.is_printing(),
                accent: DANGER,
            });
        }
        Tab::Cfs => {
            canvas.fill_rect(Rect::new(16, 80, w - 32, 420), CARD);
            canvas.draw_text(28, 98, "CFS & SPOOL STATUS", TEXT, 2);
            if st.cfs_slots.is_empty() {
                canvas.draw_text(28, 150, "NO CFS SLOTS REPORTED", MUTED, 2);
            } else {
                for (i, line) in st.cfs_slots.iter().take(8).enumerate() {
                    canvas.draw_text(28, 146 + (i as i32) * 40, line, TEXT, 2);
                }
            }
        }
        Tab::Files => {
            canvas.fill_rect(Rect::new(16, 80, w - 32, 340), CARD);
            canvas.draw_text(28, 98, "GCODE FILES", TEXT, 2);
            for (i, f) in st.files.iter().take(6).enumerate() {
                canvas.draw_text(28, 142 + (i as i32) * 42, f, TEXT, 2);
            }
            buttons.push(Button {
                rect: Rect::new(16, 440, w - 32, 72),
                label: "START FIRST FILE".into(),
                action: Action::StartFirstFile,
                enabled: !st.is_printing() && !st.files.is_empty(),
                accent: GOOD,
            });
        }
        Tab::Ota => {
            let locked = st.is_printing();
            canvas.fill_rect(Rect::new(16, 80, w - 32, 180), CARD);
            canvas.draw_text(28, 100, &format!("VERSION: {}", st.ota_version), TEXT, 2);
            canvas.draw_text(28, 136, &format!("SLOT:    {}", st.ota_slot), TEXT, 2);
            canvas.draw_text(28, 172, &format!("PHASE:   {}", st.ota_phase), MUTED, 2);
            if let Some(av) = &st.ota_available {
                canvas.draw_text(28, 210, &format!("UPDATE:  {av}"), GOOD, 2);
            }
            if let Some(err) = &st.ota_error {
                canvas.draw_text(28, 210, err, DANGER, 1);
            }
            buttons.push(Button {
                rect: Rect::new(16, 280, w - 32, 72),
                label: "CHECK UPDATES".into(),
                action: Action::OtaCheck,
                enabled: true,
                accent: ACCENT,
            });
            buttons.push(Button {
                rect: Rect::new(16, 368, w - 32, 72),
                label: if locked {
                    "INSTALL LOCKED (PRINTING)".into()
                } else {
                    "INSTALL AND REBOOT".into()
                },
                action: Action::OtaApply,
                enabled: !locked && st.ota_available.is_some(),
                accent: GOOD,
            });
            buttons.push(Button {
                rect: Rect::new(16, 456, w - 32, 72),
                label: "ROLLBACK SLOT".into(),
                action: Action::OtaRollback,
                enabled: !locked,
                accent: DANGER,
            });
        }
    }

    if !st.notice.is_empty() {
        canvas.draw_text(16, h - 110, &st.notice, WARN, 2);
    }

    for b in &buttons {
        let bg = if b.enabled { b.accent } else { DISABLED };
        canvas.fill_rect(b.rect, bg);
        canvas.draw_text(b.rect.x + 14, b.rect.y + 24, &b.label, TEXT, 2);
    }

    // Bottom Navigation Bar
    let nav_y = h - 76;
    let tab_w = w / (Tab::ALL.len() as i32);
    for (i, t) in Tab::ALL.iter().enumerate() {
        let r = Rect::new((i as i32) * tab_w + 2, nav_y, tab_w - 4, 70);
        let fill = if *t == tab { ACCENT } else { CARD };
        canvas.fill_rect(r, fill);
        canvas.draw_text(r.x + 10, r.y + 26, t.label(), TEXT, 2);
        buttons.push(Button {
            rect: r,
            label: t.label().into(),
            action: Action::SwitchTab(*t),
            enabled: true,
            accent: fill,
        });
    }

    buttons
}
