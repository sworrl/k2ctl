use std::time::Duration;

use anyhow::Result;
use clap::{Parser, Subcommand};
use serde_json::{json, Value};

#[derive(Debug, Parser)]
#[command(name = "k2tray", version, about = "OpenK2 desktop monitor and quick-control CLI")]
struct Cli {
    #[arg(long)]
    url: Option<String>,
    #[command(subcommand)]
    cmd: Cmd,
}

#[derive(Debug, Subcommand)]
enum Cmd {
    Status,
    Watch {
        #[arg(long, default_value_t = 3)]
        interval: u64,
    },
    Pause,
    Resume,
    Light {
        state: String,
    },
    Ota,
    Open,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Transition {
    JobCompleted(String),
    JobErrored(String),
    OtaAvailable(String),
}

pub fn detect_transitions(
    prev_state: &str,
    cur_state: &str,
    job_file: &str,
    prev_ota: Option<&str>,
    cur_ota: Option<&str>,
) -> Vec<Transition> {
    let mut events = Vec::new();
    if prev_state != cur_state {
        match cur_state {
            "complete" => events.push(Transition::JobCompleted(job_file.to_string())),
            "error" => events.push(Transition::JobErrored(job_file.to_string())),
            _ => {}
        }
    }
    if let Some(ver) = cur_ota {
        if prev_ota != Some(ver) {
            events.push(Transition::OtaAvailable(ver.to_string()));
        }
    }
    events
}

#[tokio::main]
async fn main() -> Result<()> {
    let cli = Cli::parse();
    let raw_url = cli
        .url
        .or_else(|| std::env::var("K2CTL_URL").ok())
        .unwrap_or_else(|| "http://192.168.13.215:8085".into());
    let base = raw_url.trim_end_matches('/').to_string();
    let http = reqwest::Client::builder()
        .timeout(Duration::from_secs(10))
        .build()?;

    match cli.cmd {
        Cmd::Status => {
            let v: Value = http.get(format!("{base}/api/status")).send().await?.json().await?;
            println!(
                "state={} file={} progress={:.1}% nozzle={:.1}C bed={:.1}C light={}",
                v.pointer("/printer/state").and_then(|s| s.as_str()).unwrap_or("?"),
                v.pointer("/job/file").and_then(|s| s.as_str()).unwrap_or("-"),
                v.pointer("/job/progress").and_then(|n| n.as_f64()).unwrap_or(0.0),
                v.pointer("/temps/nozzle/actual").and_then(|n| n.as_f64()).unwrap_or(0.0),
                v.pointer("/temps/bed/actual").and_then(|n| n.as_f64()).unwrap_or(0.0),
                v.get("light").and_then(|b| b.as_bool()).unwrap_or(false),
            );
        }
        Cmd::Watch { interval } => {
            let mut prev_state = String::new();
            let mut prev_ota: Option<String> = None;
            loop {
                if let Ok(resp) = http.get(format!("{base}/api/status")).send().await {
                    if let Ok(st) = resp.json::<Value>().await {
                        let cur_state = st
                            .pointer("/printer/state")
                            .and_then(|s| s.as_str())
                            .unwrap_or("")
                            .to_string();
                        let file = st
                            .pointer("/job/file")
                            .and_then(|s| s.as_str())
                            .unwrap_or("");
                        let cur_ota = match http.get(format!("{base}/api/ota/status")).send().await {
                            Ok(r) => r
                                .json::<Value>()
                                .await
                                .ok()
                                .and_then(|v| {
                                    v.pointer("/status/available/version")
                                        .and_then(|s| s.as_str())
                                        .map(ToOwned::to_owned)
                                }),
                            Err(_) => None,
                        };
                        for ev in detect_transitions(
                            &prev_state,
                            &cur_state,
                            file,
                            prev_ota.as_deref(),
                            cur_ota.as_deref(),
                        ) {
                            println!("alert: {ev:?}");
                        }
                        prev_state = cur_state;
                        if cur_ota.is_some() {
                            prev_ota = cur_ota;
                        }
                    }
                }
                tokio::time::sleep(Duration::from_secs(interval.max(1))).await;
            }
        }
        Cmd::Pause => {
            http.post(format!("{base}/api/print/pause"))
                .json(&json!({}))
                .send()
                .await?
                .error_for_status()?;
            println!("pause sent");
        }
        Cmd::Resume => {
            http.post(format!("{base}/api/print/resume"))
                .json(&json!({}))
                .send()
                .await?
                .error_for_status()?;
            println!("resume sent");
        }
        Cmd::Light { state } => {
            let on = matches!(state.to_ascii_lowercase().as_str(), "on" | "1" | "true");
            http.post(format!("{base}/api/light"))
                .json(&json!({ "on": on }))
                .send()
                .await?
                .error_for_status()?;
            println!("light -> {on}");
        }
        Cmd::Ota => {
            let v: Value = http
                .get(format!("{base}/api/ota/status"))
                .send()
                .await?
                .json()
                .await?;
            println!("{}", serde_json::to_string_pretty(&v)?);
        }
        Cmd::Open => {
            println!("{base}");
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cli_parses_subcommands_and_transitions_fire() {
        let cli = Cli::try_parse_from(["k2tray", "--url", "http://10.0.0.5:8085", "light", "on"])
            .unwrap();
        assert_eq!(cli.url.as_deref(), Some("http://10.0.0.5:8085"));

        let ev = detect_transitions("printing", "complete", "part.gcode", None, Some("0.3.0"));
        assert_eq!(
            ev,
            vec![
                Transition::JobCompleted("part.gcode".into()),
                Transition::OtaAvailable("0.3.0".into()),
            ]
        );
    }
}
