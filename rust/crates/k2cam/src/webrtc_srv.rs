use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use anyhow::{anyhow, bail, Result};
use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD, URL_SAFE, URL_SAFE_NO_PAD};
use base64::Engine;
use bytes::Bytes;
use chrono::Utc;
use serde::{Deserialize, Serialize};
use tokio::sync::{broadcast, Notify};
use webrtc::api::interceptor_registry::register_default_interceptors;
use webrtc::api::media_engine::{MediaEngine, MIME_TYPE_H264};
use webrtc::api::setting_engine::SettingEngine;
use webrtc::api::APIBuilder;
use webrtc::ice::mdns::MulticastDnsMode;
use webrtc::ice::network_type::NetworkType;
use webrtc::ice_transport::ice_server::RTCIceServer;
use webrtc::interceptor::registry::Registry;
use webrtc::media::Sample;
use webrtc::peer_connection::configuration::RTCConfiguration;
use webrtc::peer_connection::peer_connection_state::RTCPeerConnectionState;
use webrtc::peer_connection::sdp::session_description::RTCSessionDescription;
use webrtc::peer_connection::RTCPeerConnection;
use webrtc::rtp_transceiver::rtp_codec::{
    RTCRtpCodecCapability, RTCRtpCodecParameters, RTPCodecType,
};
use webrtc::rtp_transceiver::RTCPFeedback;
use webrtc::track::track_local::track_local_static_sample::TrackLocalStaticSample;
use webrtc::track::track_local::TrackLocal;

use crate::hub::Hub;

/// H.264 payload variants matching Go os/media/internal/webrtcsrv/server.go.
const H264_VARIANTS: &[(u8, &str)] = &[
    (102, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d001f"),
    (96, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"),
    (97, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f"),
    (98, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640c1f"),
    (99, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f"),
    (103, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=4d001f"),
    (104, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42e01f"),
    (105, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42001f"),
    (106, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=640c1f"),
    (107, "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=64001f"),
];

#[derive(Debug, Clone)]
pub struct WebRtcConfig {
    pub max_sessions: usize,
    pub connect_timeout_s: u64,
    pub include_loopback: bool,
}

impl Default for WebRtcConfig {
    fn default() -> Self {
        Self {
            max_sessions: 8,
            connect_timeout_s: 15,
            include_loopback: false,
        }
    }
}

#[derive(Debug, Clone, Serialize)]
pub struct SessionInfo {
    pub id: u64,
    pub kind: String,
    pub remote: String,
    pub state: String,
    pub created: String,
    pub connected: bool,
    pub frames: u64,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct WebRtcStats {
    pub active: usize,
    pub total: u64,
    pub closed: u64,
    pub timed_out: u64,
    pub failed: u64,
    pub rejected: u64,
    pub bad_offers: u64,
}

#[derive(Debug, Serialize, Deserialize)]
pub struct SdpJson {
    #[serde(default, rename = "type")]
    pub sdp_type: String,
    pub sdp: String,
}

#[derive(Debug)]
pub enum AnswerError {
    Busy(String),
    BadOffer(String),
    Internal(String),
}

impl std::fmt::Display for AnswerError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Busy(s) | Self::BadOffer(s) | Self::Internal(s) => f.write_str(s),
        }
    }
}

struct Session {
    id: u64,
    kind: String,
    remote: String,
    created: String,
    created_seq: u64,
    pc: Arc<RTCPeerConnection>,
    state: Mutex<String>,
    connected: AtomicBool,
    frames: AtomicU64,
    closed: AtomicBool,
    close_notify: Arc<Notify>,
}

impl Session {
    fn info(&self) -> SessionInfo {
        SessionInfo {
            id: self.id,
            kind: self.kind.clone(),
            remote: self.remote.clone(),
            state: self.state.lock().unwrap().clone(),
            created: self.created.clone(),
            connected: self.connected.load(Ordering::Relaxed),
            frames: self.frames.load(Ordering::Relaxed),
        }
    }

    async fn close(&self, srv: &WebRtcServer, reason: &str) {
        if self.closed.swap(true, Ordering::SeqCst) {
            return;
        }
        self.close_notify.notify_waiters();
        let _ = self.pc.close().await;
        let mut g = srv.inner.lock().unwrap();
        if g.sessions.remove(&self.id).is_some() {
            g.stats.closed += 1;
        }
        drop(g);
        tracing::info!("webrtc: session {} closed ({reason})", self.id);
    }
}

struct Inner {
    sessions: HashMap<u64, Arc<Session>>,
    next_id: u64,
    stats: WebRtcStats,
}

pub struct WebRtcServer {
    cfg: WebRtcConfig,
    hub: Arc<Hub>,
    api: webrtc::api::API,
    inner: Mutex<Inner>,
}

impl WebRtcServer {
    pub fn new(cfg: WebRtcConfig, hub: Arc<Hub>) -> Result<Arc<Self>> {
        let mut me = MediaEngine::default();
        let fb = vec![
            RTCPFeedback {
                typ: "goog-remb".into(),
                parameter: String::new(),
            },
            RTCPFeedback {
                typ: "ccm".into(),
                parameter: "fir".into(),
            },
            RTCPFeedback {
                typ: "nack".into(),
                parameter: String::new(),
            },
            RTCPFeedback {
                typ: "nack".into(),
                parameter: "pli".into(),
            },
        ];
        for (pt, fmtp) in H264_VARIANTS {
            me.register_codec(
                RTCRtpCodecParameters {
                    capability: RTCRtpCodecCapability {
                        mime_type: MIME_TYPE_H264.into(),
                        clock_rate: 90000,
                        channels: 0,
                        sdp_fmtp_line: (*fmtp).into(),
                        rtcp_feedback: fb.clone(),
                    },
                    payload_type: *pt,
                    ..Default::default()
                },
                RTPCodecType::Video,
            )?;
        }
        let mut registry = Registry::new();
        registry = register_default_interceptors(registry, &mut me)?;

        let mut se = SettingEngine::default();
        se.set_network_types(vec![NetworkType::Udp4]);
        se.set_ice_multicast_dns_mode(MulticastDnsMode::Disabled);
        se.set_ice_timeouts(
            Some(Duration::from_secs(5)),
            Some(Duration::from_secs(10)),
            Some(Duration::from_secs(2)),
        );
        if cfg.include_loopback {
            se.set_include_loopback_candidate(true);
        }

        let api = APIBuilder::new()
            .with_media_engine(me)
            .with_interceptor_registry(registry)
            .with_setting_engine(se)
            .build();

        Ok(Arc::new(Self {
            cfg,
            hub,
            api,
            inner: Mutex::new(Inner {
                sessions: HashMap::new(),
                next_id: 1,
                stats: WebRtcStats::default(),
            }),
        }))
    }

    pub fn record_bad_offer(&self) {
        self.inner.lock().unwrap().stats.bad_offers += 1;
    }

    pub fn stats(&self) -> WebRtcStats {
        let g = self.inner.lock().unwrap();
        let mut st = g.stats.clone();
        st.active = g.sessions.len();
        st
    }

    pub fn sessions(&self) -> Vec<SessionInfo> {
        let g = self.inner.lock().unwrap();
        let mut out: Vec<SessionInfo> = g.sessions.values().map(|s| s.info()).collect();
        out.sort_by_key(|s| s.id);
        out
    }

    pub async fn close_session(self: &Arc<Self>, id: u64) -> bool {
        let sess = self.inner.lock().unwrap().sessions.get(&id).cloned();
        if let Some(s) = sess {
            s.close(self, "closed by client").await;
            true
        } else {
            false
        }
    }

    pub async fn close_all(self: &Arc<Self>) {
        let list: Vec<Arc<Session>> = self
            .inner
            .lock()
            .unwrap()
            .sessions
            .values()
            .cloned()
            .collect();
        for s in list {
            s.close(self, "shutdown").await;
        }
    }

    async fn make_room(self: &Arc<Self>) -> Result<(), AnswerError> {
        let max = self.cfg.max_sessions.max(1);
        let victim = {
            let mut g = self.inner.lock().unwrap();
            if g.sessions.len() < max {
                return Ok(());
            }
            let oldest_unconnected = g
                .sessions
                .values()
                .filter(|s| !s.connected.load(Ordering::Relaxed))
                .min_by_key(|s| s.created_seq)
                .cloned();
            if oldest_unconnected.is_none() {
                g.stats.rejected += 1;
                return Err(AnswerError::Busy("too many active WebRTC sessions".into()));
            }
            oldest_unconnected
        };
        if let Some(v) = victim {
            v.close(self, "evicted").await;
        }
        Ok(())
    }

    pub async fn answer(
        self: &Arc<Self>,
        kind: &str,
        remote: String,
        offer_sdp: &str,
    ) -> Result<(u64, String), AnswerError> {
        if offer_sdp.trim().is_empty() {
            self.record_bad_offer();
            return Err(AnswerError::BadOffer("offer SDP is empty".into()));
        }
        if !offer_sdp.to_ascii_lowercase().contains("h264") {
            self.record_bad_offer();
            return Err(AnswerError::BadOffer("offer does not advertise H264".into()));
        }

        self.make_room().await?;

        let rtc_cfg = RTCConfiguration {
            ice_servers: vec![RTCIceServer::default()],
            ..Default::default()
        };
        let pc = Arc::new(
            self.api
                .new_peer_connection(rtc_cfg)
                .await
                .map_err(|e| AnswerError::Internal(format!("peer connection: {e}")))?,
        );

        let track = Arc::new(TrackLocalStaticSample::new(
            RTCRtpCodecCapability {
                mime_type: MIME_TYPE_H264.into(),
                clock_rate: 90000,
                ..Default::default()
            },
            "video".into(),
            "k2cam".into(),
        ));

        let sender = pc
            .add_track(Arc::clone(&track) as Arc<dyn TrackLocal + Send + Sync>)
            .await
            .map_err(|e| AnswerError::Internal(format!("add_track: {e}")))?;

        // Drain incoming RTCP packets so interceptor buffers never stall.
        let rtcp_sender = Arc::clone(&sender);
        tokio::spawn(async move {
            let mut buf = vec![0u8; 1500];
            while rtcp_sender.read(&mut buf).await.is_ok() {}
        });

        let offer = RTCSessionDescription::offer(offer_sdp.to_string())
            .map_err(|e| {
                self.record_bad_offer();
                AnswerError::BadOffer(format!("offer invalid: {e}"))
            })?;
        pc.set_remote_description(offer).await.map_err(|e| {
            self.record_bad_offer();
            AnswerError::BadOffer(format!("offer rejected: {e}"))
        })?;

        let answer = pc
            .create_answer(None)
            .await
            .map_err(|e| AnswerError::Internal(format!("create_answer: {e}")))?;
        let mut gather_complete = pc.gathering_complete_promise().await;
        pc.set_local_description(answer)
            .await
            .map_err(|e| AnswerError::Internal(format!("set_local_description: {e}")))?;

        let _ = tokio::time::timeout(Duration::from_secs(5), gather_complete.recv()).await;
        let local_sdp = pc
            .local_description()
            .await
            .ok_or_else(|| AnswerError::Internal("missing local SDP".into()))?
            .sdp;

        let (id, sess) = {
            let mut g = self.inner.lock().unwrap();
            let id = g.next_id;
            g.next_id += 1;
            g.stats.total += 1;
            let s = Arc::new(Session {
                id,
                kind: kind.to_string(),
                remote,
                created: Utc::now().to_rfc3339(),
                created_seq: id,
                pc: Arc::clone(&pc),
                state: Mutex::new("new".into()),
                connected: AtomicBool::new(false),
                frames: AtomicU64::new(0),
                closed: AtomicBool::new(false),
                close_notify: Arc::new(Notify::new()),
            });
            g.sessions.insert(id, Arc::clone(&s));
            (id, s)
        };

        let srv_state = Arc::clone(self);
        let sess_state = Arc::clone(&sess);
        let connected_notify = Arc::new(Notify::new());
        let connected_tx = Arc::clone(&connected_notify);
        pc.on_peer_connection_state_change(Box::new(move |st: RTCPeerConnectionState| {
            let srv = Arc::clone(&srv_state);
            let s = Arc::clone(&sess_state);
            let cnotify = Arc::clone(&connected_tx);
            Box::pin(async move {
                *s.state.lock().unwrap() = format!("{st:?}").to_lowercase();
                match st {
                    RTCPeerConnectionState::Connected => {
                        s.connected.store(true, Ordering::Relaxed);
                        cnotify.notify_waiters();
                    }
                    RTCPeerConnectionState::Failed => {
                        srv.inner.lock().unwrap().stats.failed += 1;
                        s.close(&srv, "peer failed").await;
                    }
                    RTCPeerConnectionState::Disconnected | RTCPeerConnectionState::Closed => {
                        s.close(&srv, "peer disconnected/closed").await;
                    }
                    _ => {}
                }
            })
        }));

        // Connect timeout watchdog (replaces Go time.AfterFunc leak fix).
        let srv_to = Arc::clone(self);
        let sess_to = Arc::clone(&sess);
        let timeout_s = self.cfg.connect_timeout_s.max(3);
        tokio::spawn(async move {
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_secs(timeout_s)) => {
                    if !sess_to.connected.load(Ordering::Relaxed) && !sess_to.closed.load(Ordering::Relaxed) {
                        srv_to.inner.lock().unwrap().stats.timed_out += 1;
                        sess_to.close(&srv_to, "connect timeout").await;
                    }
                }
                _ = sess_to.close_notify.notified() => {}
            }
        });

        // Media pump task: waits for connection, then sends H.264 Annex-B samples starting on a keyframe.
        let hub = Arc::clone(&self.hub);
        let sess_pump = Arc::clone(&sess);
        let track_pump = Arc::clone(&track);
        tokio::spawn(async move {
            tokio::select! {
                _ = connected_notify.notified() => {}
                _ = sess_pump.close_notify.notified() => return,
            }
            let mut rx = hub.subscribe();
            let mut sent_key = false;
            if let Some(kf) = hub.last_keyframe() {
                let sample = Sample {
                    data: Bytes::from(kf.annex_b()),
                    duration: kf.duration,
                    ..Default::default()
                };
                if track_pump.write_sample(&sample).await.is_ok() {
                    sess_pump.frames.fetch_add(1, Ordering::Relaxed);
                    sent_key = true;
                }
            }
            loop {
                tokio::select! {
                    _ = sess_pump.close_notify.notified() => break,
                    res = rx.recv() => {
                        match res {
                            Ok(f) => {
                                if !sent_key {
                                    if !f.key { continue; }
                                    sent_key = true;
                                }
                                let sample = Sample {
                                    data: Bytes::from(f.annex_b()),
                                    duration: f.duration,
                                    ..Default::default()
                                };
                                if let Err(e) = track_pump.write_sample(&sample).await {
                                    let msg = e.to_string().to_lowercase();
                                    if msg.contains("closed") {
                                        break;
                                    }
                                } else {
                                    sess_pump.frames.fetch_add(1, Ordering::Relaxed);
                                }
                            }
                            Err(broadcast::error::RecvError::Lagged(_)) => {
                                sent_key = false;
                            }
                            Err(broadcast::error::RecvError::Closed) => break,
                        }
                    }
                }
            }
        });

        Ok((id, local_sdp))
    }
}

pub fn decode_b64_flexible(s: &str) -> Result<Vec<u8>> {
    let clean: String = s
        .chars()
        .filter(|c| !matches!(c, '\n' | '\r' | ' ' | '\t'))
        .collect();
    for enc in [&STANDARD, &STANDARD_NO_PAD, &URL_SAFE, &URL_SAFE_NO_PAD] {
        if let Ok(b) = enc.decode(clean.as_bytes()) {
            return Ok(b);
        }
    }
    Err(anyhow!("bad base64"))
}

pub fn encode_b64(bytes: &[u8]) -> String {
    STANDARD.encode(bytes)
}

#[allow(dead_code)]
fn _check_bail() -> Result<()> {
    bail!("unused")
}
