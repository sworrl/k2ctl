package config

import (
	"reflect"
	"testing"
)

func TestFeedwatchExampleMatchesDefaults(t *testing.T) {
	c, err := Load("../../core.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Feedwatch, DefaultFeedwatch()) {
		t.Fatalf("core.example.json feedwatch %+v\ndefaults %+v", c.Feedwatch, DefaultFeedwatch())
	}
}

func TestFeedwatchValidate(t *testing.T) {
	for name, mod := range map[string]func(*FeedwatchConfig){
		"act below warn": func(f *FeedwatchConfig) { f.Act = 0.3 },
		"bad action":     func(f *FeedwatchConfig) { f.Action = "explode" },
		"bad score":      func(f *FeedwatchConfig) { f.Score = "max" },
		"short heater":   func(f *FeedwatchConfig) { f.HeaterWindowS = 30 },
		"weight":         func(f *FeedwatchConfig) { f.Detectors.Heater.Weight = -1 },
		"eval > window":  func(f *FeedwatchConfig) { f.EvalS = 60 },
	} {
		f := DefaultFeedwatch()
		mod(&f)
		if f.validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	f := DefaultFeedwatch()
	if err := f.validate(); err != nil {
		t.Fatal(err)
	}
}
