mod fb;
mod touch;
mod ui;

use std::path::PathBuf;
use std::time::{Duration, Instant};

use anyhow::Result;
use clap::Parser;
use serde_json::json;

use crate::fb::{Canvas, FbDevice};
use crate::touch::TouchDevice;
use crate::ui::{layout_and_render, Action, ScreenState, Tab};

#[derive(Debug, Parser)]
#[command(name = "k2screen", version, about = "OpenK2 touchscreen framebuffer UI")]
struct Cli {
    #[arg(short = 'c', long, default_value = "/mnt/UDISK/openk2/screen.conf")]
    conf: PathBuf,
    #[arg(long, default_value = "http://127.0.0.1:7125")]
    moonraker: String,
    #[arg(long, default_value = "http://127.0.0.1:8085")]
    k2ctl: String,
    #[arg(long, default_value = "/dev/fb0")]
    fb: PathBuf,
    #[arg(long, default_value = "/dev/input/event0")]
    touch: PathBuf,
}

async fn refresh_state(http: &reqwest::Client, k2ctl_base: &str, moon_base: &str, st: &mut ScreenState) {
    if let Ok(resp) = http.get(format!("{k2ctl_base}/api/status")).send().await {
        if let Ok(v) = resp.json::<serde_json::Value>().await {
            st.printer_state = v
                .pointer("/printer/state")
                .and_then(|s| s.as_str())
                .unwrap_or("")
                .to_string();
            st.filename = v
                .pointer("/job/file")
                .and_then(|s| s.as_str())
                .unwrap_or("")
                .to_string();
            st.progress_pct = v
                .pointer("/job/progress")
                .and_then(|n| n.as_f64())
                .unwrap_or(0.0);
            st.nozzle_c = v
                .pointer("/temps/nozzle/actual")
                .and_then(|n| n.as_f64())
                .unwrap_or(0.0);
            st.nozzle_target = v
                .pointer("/temps/nozzle/target")
                .and_then(|n| n.as_f64())
                .unwrap_or(0.0);
            st.bed_c = v
                .pointer("/temps/bed/actual")
                .and_then(|n| n.as_f64())
                .unwrap_or(0.0);
            st.bed_target = v
                .pointer("/temps/bed/target")
                .and_then(|n| n.as_f64())
                .unwrap_or(0.0);
            st.chamber_c = v
                .pointer("/chamber/temp")
                .and_then(|n| n.as_f64())
                .unwrap_or(0.0);
            st.light_on = v
                .get("light")
                .and_then(|b| b.as_bool())
                .unwrap_or(false);
            st.part_fan_pct = v
                .pointer("/fans/part")
                .and_then(|n| n.as_i64())
                .unwrap_or(0) as i32;
            st.aux_fan_pct = v
                .pointer("/fans/aux")
                .and_then(|n| n.as_i64())
                .unwrap_or(0) as i32;
            st.chamber_fan_pct = v
                .pointer("/fans/case")
                .and_then(|n| n.as_i64())
                .unwrap_or(0) as i32;
            let mut slots = Vec::new();
            if let Some(boxes) = v.pointer("/cfs/boxes").and_then(|b| b.as_array()) {
                for b in boxes {
                    if let Some(arr) = b.get("slots").and_then(|s| s.as_array()) {
                        for s in arr {
                            let label = s.get("label").and_then(|x| x.as_str()).unwrap_or("?");
                            let m = s.get("type").and_then(|x| x.as_str()).unwrap_or("-");
                            let pct = s.get("percent").and_then(|x| x.as_i64()).unwrap_or(0);
                            slots.push(format!("{label}: {m} ({pct}%)"));
                        }
                    }
                }
            }
            st.cfs_slots = slots;
        }
    }
    if let Ok(resp) = http.get(format!("{k2ctl_base}/api/ota/status")).send().await {
        if let Ok(v) = resp.json::<serde_json::Value>().await {
            st.ota_version = v
                .pointer("/status/current_version")
                .and_then(|s| s.as_str())
                .unwrap_or(env!("CARGO_PKG_VERSION"))
                .to_string();
            st.ota_slot = v
                .pointer("/status/active_slot")
                .and_then(|s| s.as_str())
                .unwrap_or("?")
                .to_ascii_uppercase();
            st.ota_phase = v
                .pointer("/status/phase")
                .and_then(|s| s.as_str())
                .unwrap_or("idle")
                .to_string();
            st.ota_available = v
                .pointer("/status/available/version")
                .and_then(|s| s.as_str())
                .map(ToOwned::to_owned);
            st.ota_error = v
                .pointer("/status/last_error")
                .and_then(|s| s.as_str())
                .map(ToOwned::to_owned);
        }
    }
    if let Ok(resp) = http.get(format!("{k2ctl_base}/api/files")).send().await {
        if let Ok(arr) = resp.json::<Vec<serde_json::Value>>().await {
            st.files = arr
                .iter()
                .filter_map(|x| x.get("path").and_then(|p| p.as_str()).map(ToOwned::to_owned))
                .take(8)
                .collect();
        }
    }
    let _ = moon_base;
}

async fn perform_action(
    http: &reqwest::Client,
    k2ctl_base: &str,
    moon_base: &str,
    action: Action,
    tab: &mut Tab,
    st: &mut ScreenState,
) {
    match action {
        Action::SwitchTab(t) => *tab = t,
        Action::TogglePauseResume => {
            let act = if st.printer_state.eq_ignore_ascii_case("paused") {
                "resume"
            } else {
                "pause"
            };
            let _ = http
                .post(format!("{k2ctl_base}/api/print/{act}"))
                .json(&json!({}))
                .send()
                .await;
        }
        Action::CancelPrint => {
            let _ = http
                .post(format!("{k2ctl_base}/api/print/cancel"))
                .json(&json!({ "confirm": true }))
                .send()
                .await;
        }
        Action::ToggleLight => {
            let _ = http
                .post(format!("{k2ctl_base}/api/light"))
                .json(&json!({ "on": !st.light_on }))
                .send()
                .await;
        }
        Action::PresetPlaTemp => {
            let _ = http
                .post(format!("{k2ctl_base}/api/gcode"))
                .json(&json!({ "script": "M104 S210\nM140 S60" }))
                .send()
                .await;
        }
        Action::PresetPetgTemp => {
            let _ = http
                .post(format!("{k2ctl_base}/api/gcode"))
                .json(&json!({ "script": "M104 S250\nM140 S75" }))
                .send()
                .await;
        }
        Action::CooldownTemp => {
            let _ = http
                .post(format!("{k2ctl_base}/api/gcode"))
                .json(&json!({ "script": "M104 S0\nM140 S0" }))
                .send()
                .await;
        }
        Action::TogglePartFan => {
            let next = if st.part_fan_pct > 0 { 0 } else { 100 };
            let _ = http
                .post(format!("{k2ctl_base}/api/fans"))
                .json(&json!({ "part": next }))
                .send()
                .await;
        }
        Action::StartFirstFile => {
            if let Some(first) = st.files.first() {
                let _ = http
                    .post(format!("{moon_base}/printer/print/start"))
                    .json(&json!({ "filename": first }))
                    .send()
                    .await;
            }
        }
        Action::OtaCheck => {
            let _ = http
                .post(format!("{k2ctl_base}/api/ota/check"))
                .json(&json!({}))
                .send()
                .await;
        }
        Action::OtaApply => {
            let _ = http
                .post(format!("{k2ctl_base}/api/ota/apply"))
                .json(&json!({ "confirm": true }))
                .send()
                .await;
        }
        Action::OtaRollback => {
            let _ = http
                .post(format!("{k2ctl_base}/api/ota/rollback"))
                .json(&json!({ "confirm": true }))
                .send()
                .await;
        }
    }
}

#[tokio::main]
async fn main() -> Result<()> {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| "k2screen=info".into()),
        )
        .init();

    let cli = Cli::parse();
    let _ = &cli.conf;

    let mut fb = FbDevice::open(&cli.fb)?;
    let mut touch = TouchDevice::open(&cli.touch, fb.width, fb.height).ok();
    let mut canvas = Canvas::new(fb.width, fb.height);

    let _ = std::fs::write("/tmp/load_done", b"");

    let http = reqwest::Client::builder()
        .timeout(Duration::from_secs(5))
        .build()?;
    let k2ctl_base = cli.k2ctl.trim_end_matches('/').to_string();
    let moon_base = cli.moonraker.trim_end_matches('/').to_string();

    let mut tab = Tab::Home;
    let mut st = ScreenState::default();
    let mut last_poll = Instant::now() - Duration::from_secs(5);

    loop {
        if last_poll.elapsed() >= Duration::from_secs(1) {
            refresh_state(&http, &k2ctl_base, &moon_base, &mut st).await;
            last_poll = Instant::now();
        }
        let buttons = layout_and_render(&mut canvas, tab, &st);
        fb.present(&canvas);
        if let Some(t) = touch.as_mut() {
            if let Some((tx, ty)) = t.poll_tap() {
                if let Some(btn) = buttons.iter().find(|b| b.enabled && b.rect.contains(tx, ty)) {
                    perform_action(&http, &k2ctl_base, &moon_base, btn.action, &mut tab, &mut st)
                        .await;
                    last_poll = Instant::now() - Duration::from_secs(2);
                }
            }
        }
        tokio::time::sleep(Duration::from_millis(16)).await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::touch::scale_axis;

    #[test]
    fn offscreen_render_and_gt9xx_touch_scale() {
        let mut canvas = Canvas::new(480, 800);
        let st = ScreenState {
            printer_state: "ready".into(),
            ota_version: "0.2.0".into(),
            ota_slot: "A".into(),
            ota_phase: "idle".into(),
            ota_available: Some("0.3.0".into()),
            ..Default::default()
        };
        let buttons = layout_and_render(&mut canvas, Tab::Ota, &st);
        assert!(canvas.pixels.iter().any(|&p| p != 0));
        assert!(buttons
            .iter()
            .any(|b| b.action == Action::OtaApply && b.enabled));

        // gt9xxnew_ts reports hi <= lo (0..0): raw panel pixels must pass through unscaled
        assert_eq!(scale_axis(240, 0, 0, 480), 240);
        assert_eq!(scale_axis(750, 0, 0, 800), 750);
    }

    #[test]
    fn ota_buttons_disabled_while_printing() {
        let mut canvas = Canvas::new(480, 800);
        let st = ScreenState {
            printer_state: "printing".into(),
            ota_version: "0.2.0".into(),
            ota_slot: "A".into(),
            ota_available: Some("0.3.0".into()),
            ..Default::default()
        };
        let buttons = layout_and_render(&mut canvas, Tab::Ota, &st);
        let apply = buttons
            .iter()
            .find(|b| b.action == Action::OtaApply)
            .unwrap();
        let rollback = buttons
            .iter()
            .find(|b| b.action == Action::OtaRollback)
            .unwrap();
        assert!(!apply.enabled);
        assert!(!rollback.enabled);
    }
}
