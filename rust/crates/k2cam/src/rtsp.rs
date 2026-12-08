use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;

use base64::{engine::general_purpose::STANDARD as B64, Engine as _};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::watch;

use crate::h264::nal_type;
use crate::hub::Hub;

pub struct RtspServer {
    pub addr: String,
    pub hub: Arc<Hub>,
    pub readers: AtomicUsize,
}

impl RtspServer {
    pub fn new(addr: impl Into<String>, hub: Arc<Hub>) -> Arc<Self> {
        Arc::new(Self {
            addr: addr.into(),
            hub,
            readers: AtomicUsize::new(0),
        })
    }

    pub async fn run(self: Arc<Self>, mut shutdown: watch::Receiver<bool>) {
        if self.addr.is_empty() {
            return;
        }
        let listener = match TcpListener::bind(&self.addr).await {
            Ok(l) => l,
            Err(e) => {
                tracing::warn!("rtsp bind {}: {e}", self.addr);
                return;
            }
        };
        tracing::info!("rtsp listening on {}", self.addr);
        loop {
            tokio::select! {
                res = listener.accept() => {
                    if let Ok((sock, _)) = res {
                        let me = Arc::clone(&self);
                        tokio::spawn(async move {
                            let _ = me.serve_client(sock).await;
                        });
                    }
                }
                _ = shutdown.changed() => break,
            }
        }
    }

    async fn serve_client(&self, stream: TcpStream) -> anyhow::Result<()> {
        let (rx_half, mut tx_half) = stream.into_split();
        let mut reader = BufReader::new(rx_half);
        let mut line = String::new();
        let mut playing = false;
        let mut sub = self.hub.subscribe();
        let mut rtp_seq: u16 = 1;
        let mut ts: u32 = 90000;

        loop {
            if !playing {
                line.clear();
                let n = reader.read_line(&mut line).await?;
                if n == 0 {
                    break;
                }
                let req_line = line.trim_end().to_string();
                let mut headers = Vec::new();
                loop {
                    line.clear();
                    if reader.read_line(&mut line).await? == 0 || line.trim().is_empty() {
                        break;
                    }
                    headers.push(line.trim_end().to_string());
                }
                let cseq = headers
                    .iter()
                    .find_map(|h| {
                        h.split_once(':')
                            .filter(|(k, _)| k.eq_ignore_ascii_case("CSeq"))
                            .map(|(_, v)| v.trim().to_string())
                    })
                    .unwrap_or_else(|| "1".into());
                let parts: Vec<&str> = req_line.split_whitespace().collect();
                let method = parts.first().copied().unwrap_or("");
                let url = parts.get(1).copied().unwrap_or("rtsp://localhost/live");

                match method {
                    "OPTIONS" => {
                        let resp = format!(
                            "RTSP/1.0 200 OK\r\nCSeq: {cseq}\r\nPublic: OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN\r\n\r\n"
                        );
                        tx_half.write_all(resp.as_bytes()).await?;
                    }
                    "DESCRIBE" => {
                        let (sps, pps) = self.hub.param_sets();
                        let sprop = match (sps, pps) {
                            (Some(s), Some(p)) => {
                                format!(";sprop-parameter-sets={},{}", B64.encode(s), B64.encode(p))
                            }
                            _ => String::new(),
                        };
                        let sdp = format!(
                            "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=k2cam\r\nc=IN IP4 0.0.0.0\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1{sprop}\r\na=control:trackID=0\r\n"
                        );
                        let resp = format!(
                            "RTSP/1.0 200 OK\r\nCSeq: {cseq}\r\nContent-Base: {url}\r\nContent-Type: application/sdp\r\nContent-Length: {}\r\n\r\n{sdp}",
                            sdp.len()
                        );
                        tx_half.write_all(resp.as_bytes()).await?;
                    }
                    "SETUP" => {
                        let resp = format!(
                            "RTSP/1.0 200 OK\r\nCSeq: {cseq}\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\nSession: k2cam1\r\n\r\n"
                        );
                        tx_half.write_all(resp.as_bytes()).await?;
                    }
                    "PLAY" => {
                        let resp = format!(
                            "RTSP/1.0 200 OK\r\nCSeq: {cseq}\r\nSession: k2cam1\r\n\r\n"
                        );
                        tx_half.write_all(resp.as_bytes()).await?;
                        playing = true;
                        self.readers.fetch_add(1, Ordering::Relaxed);
                        // Push cached keyframe first so decoders lock immediately.
                        if let Some(kf) = self.hub.last_keyframe() {
                            send_rtp_au(&mut tx_half, &kf.nalus, &mut rtp_seq, ts).await?;
                        }
                    }
                    "TEARDOWN" => {
                        let resp = format!("RTSP/1.0 200 OK\r\nCSeq: {cseq}\r\n\r\n");
                        tx_half.write_all(resp.as_bytes()).await?;
                        break;
                    }
                    _ => {
                        let resp = format!("RTSP/1.0 405 Method Not Allowed\r\nCSeq: {cseq}\r\n\r\n");
                        tx_half.write_all(resp.as_bytes()).await?;
                    }
                }
            } else {
                tokio::select! {
                    f = sub.recv() => {
                        match f {
                            Ok(frame) => {
                                let ticks = ((frame.duration.as_secs_f64()) * 90000.0).round() as u32;
                                ts = ts.wrapping_add(ticks.max(3000));
                                send_rtp_au(&mut tx_half, &frame.nalus, &mut rtp_seq, ts).await?;
                            }
                            Err(tokio::sync::broadcast::error::RecvError::Lagged(_)) => continue,
                            Err(_) => break,
                        }
                    }
                    r = reader.read_line(&mut line) => {
                        match r {
                            Ok(0) | Err(_) => break,
                            Ok(_) => {
                                if line.starts_with("TEARDOWN") {
                                    break;
                                }
                                line.clear();
                            }
                        }
                    }
                }
            }
        }
        if playing {
            self.readers.fetch_sub(1, Ordering::Relaxed);
        }
        Ok(())
    }
}

async fn send_rtp_au(
    tx: &mut tokio::net::tcp::OwnedWriteHalf,
    nalus: &[Vec<u8>],
    seq: &mut u16,
    ts: u32,
) -> anyhow::Result<()> {
    let total = nalus.len();
    for (idx, nalu) in nalus.iter().enumerate() {
        if nalu.is_empty() || matches!(nal_type(nalu), Some(9)) {
            continue;
        }
        let is_last_nal = idx + 1 == total;
        const MAX_MTU: usize = 1400;
        if nalu.len() <= MAX_MTU {
            write_interleaved_rtp(tx, *seq, ts, is_last_nal, nalu).await?;
            *seq = seq.wrapping_add(1);
        } else {
            // RFC 6184 FU-A fragmentation
            let hdr = nalu[0];
            let fu_ind = (hdr & 0x60) | 28;
            let nal_t = hdr & 0x1f;
            let payload = &nalu[1..];
            let mut off = 0;
            while off < payload.len() {
                let end = (off + MAX_MTU - 2).min(payload.len());
                let start_bit = if off == 0 { 0x80 } else { 0 };
                let end_bit = if end == payload.len() { 0x40 } else { 0 };
                let fu_hdr = start_bit | end_bit | nal_t;
                let mut pkt = Vec::with_capacity(2 + end - off);
                pkt.push(fu_ind);
                pkt.push(fu_hdr);
                pkt.extend_from_slice(&payload[off..end]);
                write_interleaved_rtp(
                    tx,
                    *seq,
                    ts,
                    is_last_nal && end == payload.len(),
                    &pkt,
                )
                .await?;
                *seq = seq.wrapping_add(1);
                off = end;
            }
        }
    }
    Ok(())
}

async fn write_interleaved_rtp(
    tx: &mut tokio::net::tcp::OwnedWriteHalf,
    seq: u16,
    ts: u32,
    marker: bool,
    payload: &[u8],
) -> anyhow::Result<()> {
    let rtp_len = 12 + payload.len();
    let mut frame = Vec::with_capacity(4 + rtp_len);
    frame.push(b'$');
    frame.push(0); // channel 0 = RTP
    frame.extend_from_slice(&(rtp_len as u16).to_be_bytes());
    frame.push(0x80); // V=2
    frame.push(if marker { 0x80 | 96 } else { 96 });
    frame.extend_from_slice(&seq.to_be_bytes());
    frame.extend_from_slice(&ts.to_be_bytes());
    frame.extend_from_slice(&0x4b32_434du32.to_be_bytes()); // SSRC
    frame.extend_from_slice(payload);
    tx.write_all(&frame).await?;
    Ok(())
}
