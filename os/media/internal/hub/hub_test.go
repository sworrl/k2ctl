package hub

import (
	"context"
	"testing"
	"time"
)

var (
	sps = []byte{0x67, 0x4d, 0x00, 0x1f}
	pps = []byte{0x68, 0xee}
)

func key() [][]byte         { return [][]byte{{0x09, 0x10}, sps, pps, {0x65, 0x88, 1}} }
func keyNoParams() [][]byte { return [][]byte{{0x65, 0x88, 2}} }
func p() [][]byte           { return [][]byte{{0x41, 0x9a, 1}} }

func TestKeyframesCarryParamSets(t *testing.T) {
	h := New()
	h.Publish(key(), time.Now())
	f := h.Publish(keyNoParams(), time.Now())
	if !f.Key || len(f.NALUs) != 3 {
		t.Fatalf("keyframe without SPS/PPS not completed: %d units", len(f.NALUs))
	}
	if h.Publish([][]byte{sps}, time.Now()) != nil {
		t.Fatal("parameter-set-only unit should not become a frame")
	}
}

func TestNewSubscriberGetsGOP(t *testing.T) {
	h := New()
	h.Publish(p(), time.Now()) // before any keyframe: not cached
	h.Publish(key(), time.Now())
	h.Publish(p(), time.Now())
	h.Publish(p(), time.Now())
	s := h.Subscribe(10)
	if len(s.C) != 3 {
		t.Fatalf("want 3 cached frames, got %d", len(s.C))
	}
	if f := <-s.C; !f.Key {
		t.Fatal("first frame must be the keyframe")
	}
}

func TestSlowSubscriberResyncsOnKeyframe(t *testing.T) {
	h := New()
	s := h.Subscribe(2)
	h.Publish(p(), time.Now()) // no keyframe yet: skipped
	if len(s.C) != 0 {
		t.Fatal("delta frame delivered before first keyframe")
	}
	h.Publish(key(), time.Now())
	h.Publish(p(), time.Now())
	h.Publish(p(), time.Now()) // queue full: dropped, now waits for keyframe
	if s.Dropped() != 1 {
		t.Fatalf("dropped %d", s.Dropped())
	}
	<-s.C
	<-s.C
	h.Publish(p(), time.Now())
	if len(s.C) != 0 {
		t.Fatal("delta frame delivered after a drop")
	}
	h.Publish(key(), time.Now())
	if f := <-s.C; !f.Key {
		t.Fatal("resync must start at a keyframe")
	}
	h.Unsubscribe(s)
	if h.Subscribers() != 0 {
		t.Fatal("unsubscribe")
	}
}

func TestNextKey(t *testing.T) {
	h := New()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.NextKey(ctx); err == nil {
		t.Fatal("expected timeout")
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		h.Publish(p(), time.Now())
		h.Publish(key(), time.Now())
	}()
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	f, err := h.NextKey(ctx2)
	if err != nil || !f.Key {
		t.Fatalf("NextKey: %v", err)
	}
}

func TestNewGenerationDropsCache(t *testing.T) {
	h := New()
	h.Publish(key(), time.Now())
	h.NewGeneration()
	if h.LastKey() != nil {
		t.Fatal("keyframe from the old camera run kept")
	}
	f := h.Publish(key(), time.Now())
	if f.Gen != 1 {
		t.Fatalf("gen %d", f.Gen)
	}
}
