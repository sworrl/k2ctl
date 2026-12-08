use std::future::Future;
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use chrono::{DateTime, Utc};
use tokio::task::JoinHandle;

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;
pub type SendFn = Arc<dyn Fn(String) -> BoxFuture<'static, anyhow::Result<()>> + Send + Sync>;
pub type ReadDutyFn = Arc<dyn Fn() -> BoxFuture<'static, anyhow::Result<f64>> + Send + Sync>;

pub fn clamp01(v: f64) -> f64 {
    v.clamp(0.0, 1.0)
}

pub fn ease_smoothstep(t: f64) -> f64 {
    let t = clamp01(t);
    t * t * (3.0 - 2.0 * t)
}

pub fn set_pin_gcode(duty: f64) -> String {
    format!("SET_PIN PIN=LED VALUE={duty:.3}")
}

pub struct Fader {
    pub steps_per_s: f64,
    pub gamma: f64,
    send_fn: SendFn,
    current_fn: Option<ReadDutyFn>,
    inner: Mutex<FaderState>,
}

struct FaderState {
    active: Option<JoinHandle<()>>,
    last_sent: Option<f64>,
}

impl Fader {
    pub fn new(steps_per_s: f64, gamma: f64, send_fn: SendFn, current_fn: Option<ReadDutyFn>) -> Arc<Self> {
        Arc::new(Self {
            steps_per_s: if steps_per_s <= 0.0 { 25.0 } else { steps_per_s },
            gamma: if gamma <= 0.0 { 2.2 } else { gamma },
            send_fn,
            current_fn,
            inner: Mutex::new(FaderState {
                active: None,
                last_sent: None,
            }),
        })
    }

    pub fn duty(&self, level: f64) -> f64 {
        clamp01(level).powf(self.gamma)
    }

    pub fn level(&self, duty: f64) -> f64 {
        clamp01(duty).powf(1.0 / self.gamma)
    }

    pub fn set(self: &Arc<Self>, level: f64, ramp: Duration) {
        let target = clamp01(level);
        let mut g = self.inner.lock().unwrap();
        if let Some(handle) = g.active.take() {
            handle.abort();
        }
        let me = Arc::clone(self);
        g.active = Some(tokio::spawn(async move {
            if let Err(e) = me.run_fade(target, ramp).await {
                tracing::debug!("light fade ended: {e}");
            }
        }));
    }

    pub fn stop(&self) {
        let mut g = self.inner.lock().unwrap();
        if let Some(handle) = g.active.take() {
            handle.abort();
        }
    }

    async fn send_duty(&self, duty: f64) -> anyhow::Result<()> {
        let gcode = set_pin_gcode(duty);
        (self.send_fn)(gcode).await?;
        self.inner.lock().unwrap().last_sent = Some(duty);
        Ok(())
    }

    async fn run_fade(&self, target: f64, ramp: Duration) -> anyhow::Result<()> {
        let target_duty = self.duty(target);
        let steps = (ramp.as_secs_f64() * self.steps_per_s).round() as usize;
        if steps <= 1 {
            return self.send_duty(target_duty).await;
        }

        let start_duty = if let Some(ref cur_fn) = self.current_fn {
            match cur_fn().await {
                Ok(d) => Some(clamp01(d)),
                Err(_) => self.inner.lock().unwrap().last_sent,
            }
        } else {
            self.inner.lock().unwrap().last_sent
        };

        let Some(start_duty) = start_duty else {
            return self.send_duty(target_duty).await;
        };

        let start_level = self.level(start_duty);
        let step_dur = ramp / (steps as u32);
        let begin = tokio::time::Instant::now();
        let mut next = begin + step_dur;
        let mut last = start_duty;

        loop {
            tokio::time::sleep_until(next).await;
            let elapsed = begin.elapsed();
            if elapsed >= ramp {
                break;
            }
            let frac = elapsed.as_secs_f64() / ramp.as_secs_f64();
            let duty = self.duty(start_level + (target - start_level) * ease_smoothstep(frac));
            if set_pin_gcode(duty) != set_pin_gcode(last) {
                self.send_duty(duty).await?;
                last = duty;
            }
            let now = tokio::time::Instant::now();
            while next <= now {
                next += step_dur;
            }
        }

        self.send_duty(target_duty).await
    }
}

pub struct IdleTimer {
    idle_off_min: u64,
    since: Option<DateTime<Utc>>,
    fired: bool,
}

impl IdleTimer {
    pub fn new(idle_off_min: u64) -> Self {
        Self {
            idle_off_min,
            since: None,
            fired: false,
        }
    }

    pub fn update(
        &mut self,
        now: DateTime<Utc>,
        idle: bool,
        duty: f64,
        known: bool,
    ) -> bool {
        if self.idle_off_min == 0 || !idle || !known || duty <= 0.01 {
            self.since = None;
            self.fired = false;
            return false;
        }
        if self.fired {
            return false;
        }
        let since = *self.since.get_or_insert(now);
        if (now - since).num_seconds() >= (self.idle_off_min as i64) * 60 {
            self.fired = true;
            return true;
        }
        false
    }

    pub fn remaining(&self, now: DateTime<Utc>) -> Option<i64> {
        if self.idle_off_min == 0 || self.fired {
            return None;
        }
        let since = self.since?;
        let left = (self.idle_off_min as i64) * 60 - (now - since).num_seconds();
        Some(left.max(0))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn smoothstep_and_gamma_curve() {
        assert_eq!(ease_smoothstep(0.0), 0.0);
        assert_eq!(ease_smoothstep(0.5), 0.5);
        assert_eq!(ease_smoothstep(1.0), 1.0);
        let send: SendFn = Arc::new(|_| Box::pin(async { Ok(()) }));
        let fader = Fader::new(25.0, 2.2, send, None);
        assert!((fader.duty(0.5) - 0.5f64.powf(2.2)).abs() < 1e-6);
    }
}
