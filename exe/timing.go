package main

// Robitronic protocol (EasyLap) parsing, lap counting and CRSF frames.
// Platform independent, covered by timing_test.go.

import (
	"encoding/binary"
	"fmt"
)

// ---------------------------------------------------------------------------
// Robitronic frames
//   Car detected (13 bytes): len=0x0D, chk, 0x84, uid(4 LE), time_ms(4 LE), hits, strength
//   Timestamp    (11 bytes): len=0x0B, chk, 0x83, time_ms(4 LE), 4 unknown bytes
// The checksum algorithm is undocumented, so frames are validated by
// length + type and the stream re-syncs byte by byte on garbage.
// ---------------------------------------------------------------------------

var robitronicInit = []byte{0x03, 0xB9, 0x01}

type Event struct {
	Passing  bool // false = clock packet
	UID      uint32
	TimeMs   uint32
	Hits     byte
	Strength byte
}

type Parser struct {
	buf      []byte
	BadBytes int
}

func (p *Parser) Feed(data []byte) []Event {
	p.buf = append(p.buf, data...)
	var out []Event
	for len(p.buf) > 0 {
		length := p.buf[0]
		var want byte
		switch length {
		case 0x0D:
			want = 0x84
		case 0x0B:
			want = 0x83
		default:
			p.buf = p.buf[1:]
			p.BadBytes++
			continue
		}
		if len(p.buf) < 3 {
			break
		}
		if p.buf[2] != want {
			p.buf = p.buf[1:]
			p.BadBytes++
			continue
		}
		if len(p.buf) < int(length) {
			break
		}
		f := p.buf[:length]
		if want == 0x84 {
			out = append(out, Event{
				Passing:  true,
				UID:      binary.LittleEndian.Uint32(f[3:7]),
				TimeMs:   binary.LittleEndian.Uint32(f[7:11]),
				Hits:     f[11],
				Strength: f[12],
			})
		} else {
			out = append(out, Event{TimeMs: binary.LittleEndian.Uint32(f[3:7])})
		}
		p.buf = p.buf[length:]
	}
	// keep the buffer from growing forever on a broken stream
	if len(p.buf) > 256 {
		p.buf = p.buf[len(p.buf)-64:]
	}
	return out
}

// ---------------------------------------------------------------------------
// Lap counting
// ---------------------------------------------------------------------------

type Lap struct {
	UID    uint32
	Num    int    // 0 = first crossing (timing started)
	Ms     uint32 // lap time (0 when Num == 0)
	BestMs uint32
}

type carState struct {
	lastT uint32
	lap   int
	best  uint32
}

type LapCounter struct {
	MinLapMs uint32
	MaxLapMs uint32
	cars     map[uint32]*carState
}

func NewLapCounter(minMs, maxMs uint32) *LapCounter {
	return &LapCounter{MinLapMs: minMs, MaxLapMs: maxMs, cars: map[uint32]*carState{}}
}

// Passing returns the lap, or ok=false when the passing is a double read.
func (c *LapCounter) Passing(uid, t uint32) (Lap, bool) {
	car, seen := c.cars[uid]
	if !seen {
		c.cars[uid] = &carState{lastT: t}
		return Lap{UID: uid}, true
	}
	dt := t - car.lastT // uint32 wrap-around is fine
	if dt < c.MinLapMs {
		return Lap{}, false
	}
	car.lastT = t
	if dt > c.MaxLapMs { // pit stop / battery change: new run
		car.lap, car.best = 0, 0
		return Lap{UID: uid}, true
	}
	car.lap++
	if car.best == 0 || dt < car.best {
		car.best = dt
	}
	return Lap{UID: uid, Num: car.lap, Ms: dt, BestMs: car.best}, true
}

// ---------------------------------------------------------------------------
// CRSF flight-mode telemetry frame and the text format the radio script reads
// ---------------------------------------------------------------------------

func crc8D5(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc ^= b
		for i := 0; i < 8; i++ {
			if crc&0x80 != 0 {
				crc = crc<<1 ^ 0xD5
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func crsfFlightMode(text string) []byte {
	if len(text) > 15 {
		text = text[:15]
	}
	body := append([]byte{0x21}, []byte(text)...)
	body = append(body, 0)
	frame := append([]byte{0xC8, byte(len(body) + 1)}, body...)
	return append(frame, crc8D5(body))
}

func fmtMs(ms uint32) string { return fmt.Sprintf("%d.%03d", ms/1000, ms%1000) }

// fmText: nil lap = "EZ WAIT"
func fmText(l *Lap) string {
	switch {
	case l == nil:
		return "EZ WAIT"
	case l.Num == 0:
		return "L0 START"
	default:
		return fmt.Sprintf("L%d %s", l.Num, fmtMs(l.Ms))
	}
}

// fake Robitronic frames for the simulator (checksum byte left at 0)
func fakePassing(uid, t uint32) []byte {
	f := make([]byte, 13)
	f[0], f[2] = 0x0D, 0x84
	binary.LittleEndian.PutUint32(f[3:7], uid)
	binary.LittleEndian.PutUint32(f[7:11], t)
	f[11], f[12] = 80, 240
	return f
}

func fakeClock(t uint32) []byte {
	f := make([]byte, 11)
	f[0], f[2] = 0x0B, 0x83
	binary.LittleEndian.PutUint32(f[3:7], t)
	return f
}
