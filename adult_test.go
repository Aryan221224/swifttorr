package main

import (
	"encoding/json"
	"testing"
)

// Adult content is a master switch: with it off nothing adult is searched or shown, whatever
// Safe search says; with it on, Safe search decides.
func TestAdultSwitchGatesSafeSearch(t *testing.T) {
	m := &Manager{set: defaultSettings()}
	if m.set.Adult {
		t.Fatal("adult content must be off by default")
	}
	m.set.NoSafeSearch = true
	if m.safeSearchOff() {
		t.Fatal("Safe search off must not show adult results while Adult content is off")
	}
	m.set.Adult = true
	if !m.safeSearchOff() {
		t.Fatal("Adult on + Safe search off should show everything")
	}
	m.set.NoSafeSearch = false
	if m.safeSearchOff() {
		t.Fatal("Safe search on still hides adult results")
	}
}

// An existing install that had Safe search off keeps seeing what it saw before the switch existed.
func TestAdultMigratesFromSafeSearch(t *testing.T) {
	for _, c := range []struct {
		state string
		want  bool
	}{
		{`{"settings":{"downloadDir":"X","noSafeSearch":true}}`, true},
		{`{"settings":{"downloadDir":"X","noSafeSearch":false}}`, false},
		{`{"settings":{"downloadDir":"X","noSafeSearch":true,"adult":false}}`, false},
	} {
		var p persisted
		b := []byte(c.state)
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		migrateAdult(b, &p.Settings)
		if p.Settings.Adult != c.want {
			t.Errorf("%s: adult=%v want %v", c.state, p.Settings.Adult, c.want)
		}
	}
}
