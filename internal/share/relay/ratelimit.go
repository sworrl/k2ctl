package relay

import (
	"sync"
	"time"
)

// Limiter is a per-key token bucket: Rate tokens per second up to Burst. Keys are
// client addresses; they live in memory only and are never logged by the limiter.
type Limiter struct {
	Rate  float64
	Burst float64
	Now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
	ops     int
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewLimiter returns a limiter with the documented defaults: 10 r/s, burst 30.
func NewLimiter() *Limiter {
	return &Limiter{Rate: 10, Burst: 30, Now: time.Now, buckets: map[string]*bucket{}}
}

// Allow takes one token for key, reporting whether one was there.
func (l *Limiter) Allow(key string) bool {
	now := l.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[string]*bucket{}
	}
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.Burst, last: now}
		l.buckets[key] = b
	} else {
		b.tokens += now.Sub(b.last).Seconds() * l.Rate
		if b.tokens > l.Burst {
			b.tokens = l.Burst
		}
		b.last = now
	}
	// Sweep idle buckets now and then so a scan of addresses cannot grow the map
	// without bound; a bucket idle for a minute is full again anyway.
	if l.ops++; l.ops%1024 == 0 && len(l.buckets) > 1024 {
		for k, ob := range l.buckets {
			if now.Sub(ob.last) > time.Minute {
				delete(l.buckets, k)
			}
		}
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
