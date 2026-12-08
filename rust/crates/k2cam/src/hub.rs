use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use tokio::sync::{broadcast, watch};

use crate::h264::{has_idr, has_vcl, join_annex_b, param_sets, with_param_sets};

#[derive(Debug, Clone)]
pub struct Frame {
    pub nalus: Vec<Vec<u8>>,
    pub key: bool,
    pub time: Instant,
    pub duration: Duration,
    pub seq: u64,
    pub gen: u64,
}

impl Frame {
    pub fn size(&self) -> usize {
        self.nalus.iter().map(|n| n.len()).sum()
    }

    pub fn annex_b(&self) -> Vec<u8> {
        join_annex_b(&self.nalus)
    }
}

#[derive(Debug, Clone, Default)]
pub struct HubStats {
    pub frames: u64,
    pub bytes: u64,
    pub gen: u64,
    pub subscribers: usize,
}

pub struct Hub {
    inner: Mutex<HubInner>,
    tx: broadcast::Sender<Arc<Frame>>,
    key_tx: watch::Sender<Option<Arc<Frame>>>,
}

struct HubInner {
    sps: Option<Vec<u8>>,
    pps: Option<Vec<u8>>,
    last_key: Option<Arc<Frame>>,
    last_frame: Option<Arc<Frame>>,
    seq: u64,
    gen: u64,
    last_time: Option<Instant>,
    frames: u64,
    bytes: u64,
}

impl Hub {
    pub fn new() -> Arc<Self> {
        let (tx, _) = broadcast::channel(64);
        let (key_tx, _) = watch::channel(None);
        Arc::new(Self {
            inner: Mutex::new(HubInner {
                sps: None,
                pps: None,
                last_key: None,
                last_frame: None,
                seq: 0,
                gen: 0,
                last_time: None,
                frames: 0,
                bytes: 0,
            }),
            tx,
            key_tx,
        })
    }

    pub fn new_generation(&self) -> u64 {
        let mut g = self.inner.lock().unwrap();
        g.gen += 1;
        g.last_key = None;
        g.last_frame = None;
        g.last_time = None;
        let _ = self.key_tx.send(None);
        g.gen
    }

    pub fn publish(&self, au: Vec<Vec<u8>>, now: Instant) -> Option<Arc<Frame>> {
        let mut g = self.inner.lock().unwrap();
        let (sps, pps) = param_sets(&au);
        if sps.is_some() {
            g.sps = sps;
        }
        if pps.is_some() {
            g.pps = pps;
        }
        if !has_vcl(&au) {
            return None;
        }
        let key = has_idr(&au);
        let nalus = if key {
            with_param_sets(au, g.sps.as_deref(), g.pps.as_deref())
        } else {
            au
        };
        let dur = g
            .last_time
            .map(|lt| now.saturating_duration_since(lt).min(Duration::from_millis(500)))
            .unwrap_or(Duration::from_millis(67));
        g.last_time = Some(now);
        g.seq += 1;
        let frame = Arc::new(Frame {
            nalus,
            key,
            time: now,
            duration: dur,
            seq: g.seq,
            gen: g.gen,
        });
        g.frames += 1;
        g.bytes += frame.size() as u64;
        g.last_frame = Some(Arc::clone(&frame));
        if key {
            g.last_key = Some(Arc::clone(&frame));
            let _ = self.key_tx.send(Some(Arc::clone(&frame)));
        }
        drop(g);
        let _ = self.tx.send(Arc::clone(&frame));
        Some(frame)
    }

    pub fn subscribe(&self) -> broadcast::Receiver<Arc<Frame>> {
        self.tx.subscribe()
    }

    pub fn key_watch(&self) -> watch::Receiver<Option<Arc<Frame>>> {
        self.key_tx.subscribe()
    }

    pub fn last_keyframe(&self) -> Option<Arc<Frame>> {
        self.inner.lock().unwrap().last_key.clone()
    }

    pub fn param_sets(&self) -> (Option<Vec<u8>>, Option<Vec<u8>>) {
        let g = self.inner.lock().unwrap();
        (g.sps.clone(), g.pps.clone())
    }

    pub fn stats(&self) -> HubStats {
        let g = self.inner.lock().unwrap();
        HubStats {
            frames: g.frames,
            bytes: g.bytes,
            gen: g.gen,
            subscribers: self.tx.receiver_count(),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hub_attaches_param_sets_to_idr() {
        let hub = Hub::new();
        let sps = vec![0x67, 0x42, 0x00, 0x1e];
        let pps = vec![0x68, 0xce, 0x38, 0x80];
        let idr = vec![0x65, 0x88, 0x84];
        hub.publish(vec![sps.clone(), pps.clone()], Instant::now());
        let f = hub.publish(vec![idr], Instant::now()).unwrap();
        assert!(f.key);
        assert_eq!(f.nalus.len(), 3);
        assert!(hub.last_keyframe().is_some());
    }
}
