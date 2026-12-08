mod config;
mod devsock;
mod faults_store;
mod feedwatch;
mod light;
mod ota_service;
mod prep;
mod rs485;
mod safety;
mod service;
mod sound;
mod sysinfo;
mod unclog;
mod wifi;

use std::path::Path;
use std::sync::Arc;

use clap::Parser;
use config::Config;
use service::{build_dev_server, Service, VERSION};
use tokio::sync::watch;

#[derive(Parser)]
#[command(name = "k2core", about = "OpenK2 core safety, CFS, unclog, feedwatch & OTA daemon")]
struct Cli {
    #[arg(long = "config", default_value = "/mnt/UDISK/openk2/core.json")]
    config: String,
    #[arg(long = "print-default-config")]
    print_default_config: bool,
    #[arg(long = "version")]
    version: bool,
    #[arg(long = "stderr")]
    stderr: bool,
}

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    let cli = Cli::parse();
    if cli.version {
        println!("k2core {VERSION}");
        return Ok(());
    }
    if cli.print_default_config {
        println!("{}", serde_json::to_string_pretty(&Config::default())?);
        return Ok(());
    }

    let filter = tracing_subscriber::EnvFilter::try_from_default_env()
        .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info"));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    let cfg = Config::load(Path::new(&cli.config))?;
    tracing::info!("k2core {VERSION} starting (config: {})", cli.config);

    let (shutdown_tx, shutdown_rx) = watch::channel(false);

    let svc = Service::new(cfg.clone()).await;
    svc.wire_callbacks().await;
    svc.run_loops(shutdown_rx.clone()).await;
    svc.ota.spawn_background(shutdown_rx.clone());

    let devsock = build_dev_server(&svc);
    let sd_dev = shutdown_rx.clone();
    let dev_task = tokio::spawn(async move {
        devsock.run(sd_dev).await;
    });

    let mr = Arc::clone(&svc.mr);
    let sd_mr = shutdown_rx.clone();
    let mr_task = tokio::spawn(async move {
        mr.run(sd_mr).await;
    });

    tokio::signal::ctrl_c().await?;
    tracing::info!("k2core shutting down");
    let _ = shutdown_tx.send(true);
    let _ = tokio::join!(dev_task, mr_task);
    Ok(())
}
