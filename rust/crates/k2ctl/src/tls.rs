use std::path::Path;
use std::sync::Arc;

use anyhow::{anyhow, Context, Result};
use base64::engine::general_purpose::STANDARD;
use base64::Engine;
use rustls::pki_types::{
    CertificateDer, PrivateKeyDer, PrivatePkcs1KeyDer, PrivatePkcs8KeyDer, PrivateSec1KeyDer,
};
use rustls::ServerConfig;
use tokio_rustls::TlsAcceptor;

pub fn load_tls_acceptor(cert_path: &Path, key_path: &Path) -> Result<TlsAcceptor> {
    let cert_pem = std::fs::read_to_string(cert_path)
        .with_context(|| format!("read TLS cert {}", cert_path.display()))?;
    let key_pem = std::fs::read_to_string(key_path)
        .with_context(|| format!("read TLS key {}", key_path.display()))?;

    let certs = parse_pem_certs(&cert_pem)?;
    if certs.is_empty() {
        return Err(anyhow!("no certificates found in {}", cert_path.display()));
    }
    let key = parse_pem_private_key(&key_pem)?;

    let mut config = ServerConfig::builder()
        .with_no_client_auth()
        .with_single_cert(certs, key)?;
    config.alpn_protocols = vec![b"h2".to_vec(), b"http/1.1".to_vec()];
    Ok(TlsAcceptor::from(Arc::new(config)))
}

fn parse_pem_blocks(pem: &str) -> Result<Vec<(String, Vec<u8>)>> {
    let mut blocks = Vec::new();
    let mut label: Option<String> = None;
    let mut b64 = String::new();
    for line in pem.lines() {
        let line = line.trim();
        if let Some(rest) = line.strip_prefix("-----BEGIN ") {
            if let Some(lbl) = rest.strip_suffix("-----") {
                label = Some(lbl.trim().to_string());
                b64.clear();
                continue;
            }
        }
        if let Some(rest) = line.strip_prefix("-----END ") {
            if let Some(lbl) = rest.strip_suffix("-----") {
                if let Some(open_lbl) = label.take() {
                    if open_lbl == lbl.trim() {
                        let der = STANDARD
                            .decode(b64.as_bytes())
                            .with_context(|| format!("decode PEM block {open_lbl}"))?;
                        blocks.push((open_lbl, der));
                    }
                }
                b64.clear();
                continue;
            }
        }
        if label.is_some() && !line.is_empty() {
            b64.push_str(line);
        }
    }
    Ok(blocks)
}

fn parse_pem_certs(pem: &str) -> Result<Vec<CertificateDer<'static>>> {
    let mut certs = Vec::new();
    for (label, der) in parse_pem_blocks(pem)? {
        if label == "CERTIFICATE" {
            certs.push(CertificateDer::from(der));
        }
    }
    Ok(certs)
}

fn parse_pem_private_key(pem: &str) -> Result<PrivateKeyDer<'static>> {
    for (label, der) in parse_pem_blocks(pem)? {
        match label.as_str() {
            "PRIVATE KEY" => return Ok(PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(der))),
            "RSA PRIVATE KEY" => return Ok(PrivateKeyDer::Pkcs1(PrivatePkcs1KeyDer::from(der))),
            "EC PRIVATE KEY" => return Ok(PrivateKeyDer::Sec1(PrivateSec1KeyDer::from(der))),
            _ => {}
        }
    }
    Err(anyhow!("no supported private key block found"))
}
