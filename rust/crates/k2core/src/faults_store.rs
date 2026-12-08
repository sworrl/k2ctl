use std::collections::VecDeque;
use std::sync::Mutex;

use chrono::{DateTime, Utc};
use k2_proto::faults::{lookup_code, FaultRecord};

pub fn new_record(code: i32, now: DateTime<Utc>) -> FaultRecord {
    let entry = lookup_code(code);
    let key = entry
        .and_then(|e| e.key.map(|k| format!("key{k}")))
        .unwrap_or_default();
    FaultRecord {
        id: String::new(),
        time: now.to_rfc3339(),
        code,
        key,
        source: entry.map(|e| e.source.clone()).unwrap_or_else(|| "k2core".into()),
        severity: entry.map(|e| e.severity.clone()).unwrap_or_else(|| "error".into()),
        message: entry.map(|e| e.message.clone()).unwrap_or_default(),
        raw_msg: String::new(),
        values: Vec::new(),
        printing: false,
        action: String::new(),
        acknowledged: false,
    }
}

pub struct FaultStore {
    max_history: usize,
    inner: Mutex<StoreInner>,
}

struct StoreInner {
    next_seq: u64,
    active: Vec<FaultRecord>,
    history: VecDeque<FaultRecord>,
}

impl FaultStore {
    pub fn new(max_history: usize) -> Self {
        Self {
            max_history: max_history.max(10),
            inner: Mutex::new(StoreInner {
                next_seq: 1,
                active: Vec::new(),
                history: VecDeque::new(),
            }),
        }
    }

    pub fn add(&self, mut rec: FaultRecord) -> FaultRecord {
        let mut g = self.inner.lock().unwrap();
        let id = format!("f-{}", g.next_seq);
        g.next_seq += 1;
        rec.id = id.clone();

        // Replace any active record with the same code+key or append a fresh active fault.
        if let Some(existing) = g
            .active
            .iter_mut()
            .find(|r| r.code == rec.code && r.raw_msg == rec.raw_msg)
        {
            *existing = rec.clone();
        } else {
            g.active.push(rec.clone());
        }

        g.history.push_back(rec.clone());
        while g.history.len() > self.max_history {
            g.history.pop_front();
        }
        rec
    }

    pub fn ack(&self, id: &str) -> usize {
        let mut g = self.inner.lock().unwrap();
        if id.is_empty() {
            let n = g.active.len();
            g.active.clear();
            return n;
        }
        let before = g.active.len();
        g.active.retain(|r| r.id != id);
        before - g.active.len()
    }

    pub fn active(&self) -> Vec<FaultRecord> {
        self.inner.lock().unwrap().active.clone()
    }

    pub fn history(&self, limit: usize) -> Vec<FaultRecord> {
        let g = self.inner.lock().unwrap();
        let len = g.history.len();
        let skip = len.saturating_sub(limit);
        g.history.iter().skip(skip).cloned().collect()
    }
}
