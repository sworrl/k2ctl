use chrono::{DateTime, Duration, Utc};
use k2_proto::faults::{
    CODE_HEATERS_OFF, CODE_KLIPPY_SHUTDOWN, CODE_POWER_LOSS, CODE_RUNOUT,
};
use k2_proto::printer::{as_float, as_string, PrinterSnapshot, StateStore};

use crate::config::SafetyConfig;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ActionKind {
    HeatersOff,
    Fault,
}

#[derive(Debug, Clone)]
pub struct SafetyAction {
    pub kind: ActionKind,
    pub code: i32,
    pub reason: String,
}

pub struct Monitor {
    cfg: SafetyConfig,
    prev_state: String,
    prev_klippy: String,
    post_cancel_at: Option<DateTime<Utc>>,
    idle_since: Option<DateTime<Utc>>,
    idle_sig: String,
    paused_since: Option<DateTime<Utc>>,
    paused_sig: String,
    power_loss: bool,
    runout_seen: bool,
}

impl Monitor {
    pub fn new(cfg: SafetyConfig) -> Self {
        Self {
            cfg,
            prev_state: String::new(),
            prev_klippy: String::new(),
            post_cancel_at: None,
            idle_since: None,
            idle_sig: String::new(),
            paused_since: None,
            paused_sig: String::new(),
            power_loss: false,
            runout_seen: false,
        }
    }

    pub fn tick(
        &mut self,
        now: DateTime<Utc>,
        sn: &PrinterSnapshot,
        busy: bool,
    ) -> Vec<SafetyAction> {
        let mut out = Vec::new();
        let ps = sn.print_state().to_string();
        let klippy = sn.klippy_state().to_string();

        if klippy == "shutdown" && self.prev_klippy != "shutdown" {
            let msg = sn.str("webhooks", "state_message");
            let reason = if msg.is_empty() {
                "Klipper entered shutdown".into()
            } else {
                format!("Klipper shutdown: {msg}")
            };
            out.push(SafetyAction {
                kind: ActionKind::Fault,
                code: CODE_KLIPPY_SHUTDOWN,
                reason,
            });
        }
        self.prev_klippy = klippy;

        let active = sn.active() || busy;

        // Post-cancel / post-error heater shutoff guard
        if (ps == "cancelled" || ps == "error")
            && self.prev_state != "cancelled"
            && self.prev_state != "error"
            && self.cfg.heaters_off_after_cancel_s > 0
            && sn.any_heater_on()
        {
            self.post_cancel_at =
                Some(now + Duration::seconds(self.cfg.heaters_off_after_cancel_s as i64));
        }
        if ps == "printing" || ps == "standby" || !sn.any_heater_on() {
            self.post_cancel_at = None;
        }
        if let Some(deadline) = self.post_cancel_at {
            if now >= deadline && sn.any_heater_on() && !active {
                self.post_cancel_at = None;
                out.push(SafetyAction {
                    kind: ActionKind::HeatersOff,
                    code: CODE_HEATERS_OFF,
                    reason: format!(
                        "heaters still on {} s after print {ps}",
                        self.cfg.heaters_off_after_cancel_s
                    ),
                });
            }
        }

        // Runout check: printing and toolhead sensor reads empty with progress < 0.995
        if ps == "printing" {
            if let Some(false) = sn.filament_detected() {
                if !self.runout_seen {
                    let prog = sn.num("display_status", "progress")
                        .max(sn.num("virtual_sdcard", "progress"));
                    if prog < 0.995 {
                        self.runout_seen = true;
                        out.push(SafetyAction {
                            kind: ActionKind::Fault,
                            code: CODE_RUNOUT,
                            reason: format!(
                                "toolhead filament sensor reports empty at {:.1}% progress",
                                prog * 100.0
                            ),
                        });
                    }
                }
            } else {
                self.runout_seen = false;
            }
        } else {
            self.runout_seen = false;
        }

        // Idle heater timeout
        let sig = heater_sig(sn);
        if !active && sn.any_heater_on() && self.cfg.idle_heater_timeout_min > 0 {
            if self.idle_since.is_none() || self.idle_sig != sig {
                self.idle_since = Some(now);
                self.idle_sig = sig.clone();
            } else if let Some(since) = self.idle_since {
                if now - since >= Duration::minutes(self.cfg.idle_heater_timeout_min as i64) {
                    self.idle_since = Some(now);
                    out.push(SafetyAction {
                        kind: ActionKind::HeatersOff,
                        code: CODE_HEATERS_OFF,
                        reason: format!(
                            "heaters left on while idle for {} min",
                            self.cfg.idle_heater_timeout_min
                        ),
                    });
                }
            }
        } else {
            self.idle_since = None;
            self.idle_sig.clear();
        }

        // Paused heater timeout
        if ps == "paused" && !busy && sn.any_heater_on() && self.cfg.paused_heater_timeout_min > 0
        {
            if self.paused_since.is_none() || self.paused_sig != sig {
                self.paused_since = Some(now);
                self.paused_sig = sig;
            } else if let Some(since) = self.paused_since {
                if now - since >= Duration::minutes(self.cfg.paused_heater_timeout_min as i64) {
                    self.paused_since = Some(now);
                    out.push(SafetyAction {
                        kind: ActionKind::HeatersOff,
                        code: CODE_HEATERS_OFF,
                        reason: format!(
                            "heaters left on while paused for {} min",
                            self.cfg.paused_heater_timeout_min
                        ),
                    });
                }
            }
        } else {
            self.paused_since = None;
            self.paused_sig.clear();
        }

        // Power loss pending notification
        let pl = sn.power_loss_pending();
        if pl && !self.power_loss && !active {
            out.push(SafetyAction {
                kind: ActionKind::Fault,
                code: CODE_POWER_LOSS,
                reason: "Klipper reports an interrupted print that could be resumed.".into(),
            });
        }
        self.power_loss = pl;
        self.prev_state = ps;
        out
    }
}

fn heater_sig(sn: &PrinterSnapshot) -> String {
    let mut pairs: Vec<(String, f64)> = sn.heaters().into_iter().collect();
    pairs.sort_by(|a, b| a.0.cmp(&b.0));
    pairs
        .into_iter()
        .map(|(k, v)| format!("{k}={v:.1};"))
        .collect::<Vec<_>>()
        .join("")
}

#[allow(dead_code)]
fn _unused_helpers_check() {
    let _ = as_float;
    let _ = as_string;
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn post_cancel_turns_heaters_off_after_grace() {
        let mut mon = Monitor::new(SafetyConfig::default());
        let t0 = Utc::now();

        let st = StateStore::new();
        st.merge(json!({
            "webhooks": {"state": "ready"},
            "print_stats": {"state": "cancelled"},
            "extruder": {"target": 210.0}
        }).as_object().unwrap());
        let sn = st.snapshot();
        assert!(mon.tick(t0, &sn, false).is_empty());

        let actions = mon.tick(t0 + Duration::seconds(61), &sn, false);
        assert_eq!(actions.len(), 1);
        assert_eq!(actions[0].kind, ActionKind::HeatersOff);
        assert_eq!(actions[0].code, CODE_HEATERS_OFF);
    }

    #[test]
    fn idle_timeout_triggers_after_30_min() {
        let mut mon = Monitor::new(SafetyConfig::default());
        let t0 = Utc::now();
        let st = StateStore::new();
        st.merge(json!({
            "webhooks": {"state": "ready"},
            "print_stats": {"state": "standby"},
            "heater_bed": {"target": 60.0}
        }).as_object().unwrap());
        let sn = st.snapshot();
        assert!(mon.tick(t0, &sn, false).is_empty());
        let actions = mon.tick(t0 + Duration::minutes(31), &sn, false);
        assert_eq!(actions.len(), 1);
        assert_eq!(actions[0].code, CODE_HEATERS_OFF);
    }
}
