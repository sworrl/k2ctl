use anyhow::{anyhow, Context, Result};
use serde_json::{json, Map, Value};
use std::sync::atomic::{AtomicI64, Ordering};
use std::time::Duration;

#[cfg(unix)]
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
#[cfg(unix)]
use tokio::net::UnixStream;

pub struct KlippyClient {
    pub path: String,
    next_id: AtomicI64,
}

impl KlippyClient {
    pub fn new(path: impl Into<String>) -> Self {
        Self {
            path: path.into(),
            next_id: AtomicI64::new(1),
        }
    }

    pub async fn call(
        &self,
        method: &str,
        params: Option<Value>,
        timeout: Duration,
    ) -> Result<Map<String, Value>> {
        tokio::time::timeout(timeout, self.call_inner(method, params))
            .await
            .map_err(|_| anyhow!("klipper {method}: timed out after {timeout:?}"))?
    }

    #[cfg(unix)]
    async fn call_inner(&self, method: &str, params: Option<Value>) -> Result<Map<String, Value>> {
        let stream = UnixStream::connect(&self.path)
            .await
            .with_context(|| format!("connect klippy uds {}", self.path))?;
        let (rx, mut tx) = stream.into_split();
        let id = self.next_id.fetch_add(1, Ordering::Relaxed);
        let req = json!({
            "id": id,
            "method": method,
            "params": params.unwrap_or_else(|| json!({})),
        });
        let mut bytes = serde_json::to_vec(&req)?;
        bytes.push(0x03);
        tx.write_all(&bytes).await?;
        tx.flush().await?;

        let mut reader = BufReader::new(rx);
        let mut buf = Vec::new();
        loop {
            buf.clear();
            let n = reader.read_until(0x03, &mut buf).await?;
            if n == 0 {
                return Err(anyhow!("klipper {method}: unexpected EOF"));
            }
            if buf.last() == Some(&0x03) {
                buf.pop();
            }
            let Ok(msg) = serde_json::from_slice::<Value>(&buf) else {
                continue;
            };
            if msg.get("id").and_then(|v| v.as_i64()) != Some(id) {
                continue;
            }
            if let Some(err) = msg.get("error").filter(|v| !v.is_null()) {
                let text = err
                    .get("message")
                    .or_else(|| err.get("error"))
                    .and_then(|v| v.as_str())
                    .map(|s| s.to_string())
                    .unwrap_or_else(|| err.to_string());
                return Err(anyhow!("klipper {method}: {text}"));
            }
            return Ok(msg
                .get("result")
                .and_then(|v| v.as_object())
                .cloned()
                .unwrap_or_default());
        }
    }

    #[cfg(not(unix))]
    async fn call_inner(&self, method: &str, _params: Option<Value>) -> Result<Map<String, Value>> {
        Err(anyhow!("klipper UDS ({}) unavailable on non-unix host for {method}", self.path))
    }
}
