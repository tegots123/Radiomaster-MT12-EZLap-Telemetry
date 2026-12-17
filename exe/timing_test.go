package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// Example frames from the published Robitronic protocol description
func TestParserDocumentedFrames(t *testing.T) {
	car := mustHex("0DBD841E080000E736000055F9")
	clk := mustHex("0B5C839B3A000014D00102")
	p := &Parser{}
	// junk, then frames split across reads
	ev := p.Feed(append([]byte{0x00, 0x55}, append(clk, car[:5]...)...))
	ev = append(ev, p.Feed(append(car[5:], clk...))...)
	if len(ev) != 3 {
		t.Fatalf("want 3 events, got %d: %+v", len(ev), ev)
	}
	if ev[0].Passing || ev[0].TimeMs != 15003 {
		t.Errorf("clock: %+v", ev[0])
	}
	if !ev[1].Passing || ev[1].UID != 2078 || ev[1].TimeMs != 14055 || ev[1].Hits != 85 || ev[1].Strength != 249 {
		t.Errorf("passing: %+v", ev[1])
	}
	if p.BadBytes != 2 {
		t.Errorf("bad bytes = %d", p.BadBytes)
	}
}

func TestParserFakeFramesRoundTrip(t *testing.T) {
	p := &Parser{}
	ev := p.Feed(append(fakeClock(5000), fakePassing(123456, 17069)...))
	if len(ev) != 2 || ev[1].UID != 123456 || ev[1].TimeMs != 17069 {
		t.Fatalf("%+v", ev)
	}
}

func TestLapCounter(t *testing.T) {
	c := NewLapCounter(3000, 120000)
	type step struct {
		uid, t uint32
		ok     bool
		num    int
		ms     uint32
		best   uint32
	}
	steps := []step{
		{1, 0, true, 0, 0, 0},    // first crossing
		{1, 500, false, 0, 0, 0}, // double read
		{1, 18000, true, 1, 18000, 18000},
		{1, 35500, true, 2, 17500, 17500},
		{2, 1000, true, 0, 0, 0}, // other car starts
		{1, 54000, true, 3, 18500, 17500},
		{1, 300000, true, 0, 0, 0}, // pit stop -> new run
		{1, 316000, true, 1, 16000, 16000},
	}
	for i, s := range steps {
		l, ok := c.Passing(s.uid, s.t)
		if ok != s.ok || (ok && (l.Num != s.num || l.Ms != s.ms || l.BestMs != s.best)) {
			t.Errorf("step %d: got %+v ok=%v, want %+v", i, l, ok, s)
		}
	}
}

func TestLapCounterWrap(t *testing.T) {
	c := NewLapCounter(3000, 120000)
	c.Passing(9, 0xFFFFF000)
	l, ok := c.Passing(9, 0x00003000) // decoder clock wrapped
	if !ok || l.Ms != 0x4000 {
		t.Fatalf("%+v %v", l, ok)
	}
}

func TestCRSF(t *testing.T) {
	if got := crc8D5([]byte("123456789")); got != 0xBC {
		t.Fatalf("CRC-8/DVB-S2 check value: got %#x want 0xBC", got)
	}
	// same bytes the ESP32 firmware and the Python script produce
	want := mustHex("C80D214C31322032332E34353600" + "5F")
	got := crsfFlightMode(fmText(&Lap{Num: 12, Ms: 23456}))
	if !bytes.Equal(got, want) {
		t.Fatalf("frame %X want %X", got, want)
	}
	if fmText(nil) != "EZ WAIT" || fmText(&Lap{}) != "L0 START" {
		t.Fatal("fmText")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	path := t.TempDir() + "/ezlap.ini"
	c := defaultConfig(path)
	c.UID, c.BasePort, c.MinLap = 2078, "COM7", 4.5
	if err := c.save(); err != nil {
		t.Fatal(err)
	}
	r := loadConfig(path)
	if r.UID != 2078 || r.BasePort != "COM7" || r.MinLap != 4.5 || r.MaxLap != 120 || r.Listen != "auto" {
		t.Fatalf("%+v", r)
	}
}
