package main

// ezlap.exe - EasyLap lap times to a RadioMaster MT12 (via a trackside ELRS receiver)
//
// Double-click and go:
//   * finds the EasyLap decoder by itself (USB, CP2110)
//   * finds the trackside ESP32 by itself (any COM port that answers PING)
//   * if ZRound is already using the decoder, it just listens alongside it
//   * asks for your transponder number once and stores it in ezlap.ini
//   * reconnects automatically if anything is unplugged

import (
	"bufio"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const version = "1.3"

// rawDump prints every raw USB report from the decoder (-raw)
var rawDump bool

func hexTrim(b []byte) string {
	end := len(b)
	for end > 1 && b[end-1] == 0 {
		end--
	}
	var sb strings.Builder
	for i, x := range b[:end] {
		if i > 0 {
			sb.WriteByte(' ')
		}
		fmt.Fprintf(&sb, "%02X", x)
	}
	if end < len(b) {
		fmt.Fprintf(&sb, " (+%d zero bytes)", len(b)-end)
	}
	return sb.String()
}

// ---------------------------------------------------------------------------
// Platform interfaces (Windows implementations in *_windows.go)
// ---------------------------------------------------------------------------

type Decoder interface {
	Data() <-chan []byte // closed when the device goes away
	Start() error        // configure the UART and send the start command
	Close()
}

type SerialPort interface {
	Read(p []byte) (int, error) // returns after ~100 ms with n=0 if nothing arrived
	Write(p []byte) (int, error)
	Close() error
}

// ---------------------------------------------------------------------------
// Config (ezlap.ini next to the exe)
// ---------------------------------------------------------------------------

type Config struct {
	UID      int64 // -1 = not set yet, 0 = show every car
	BasePort string
	CrsfPort string
	MinLap   float64
	MaxLap   float64
	Listen   string // auto | always | never
	DecID    string // USB ID of the decoder, e.g. 10C4:EA80
	DecPort  string // COM port of the decoder, if it is a serial device
	path     string
}

func defaultConfig(path string) *Config {
	return &Config{UID: -1, MinLap: 3, MaxLap: 120, Listen: "auto", DecID: "10C4:EA80", path: path}
}

func loadConfig(path string) *Config {
	c := defaultConfig(path)
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "transponder":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				c.UID = n
			}
		case "trackside_port":
			c.BasePort = strings.ToUpper(v)
		case "adapter_port":
			c.CrsfPort = strings.ToUpper(v)
		case "min_lap":
			if x, err := strconv.ParseFloat(v, 64); err == nil {
				c.MinLap = x
			}
		case "max_lap":
			if x, err := strconv.ParseFloat(v, 64); err == nil {
				c.MaxLap = x
			}
		case "listen_only":
			c.Listen = strings.ToLower(v)
		case "decoder_usb_id":
			if v != "" {
				c.DecID = strings.ToUpper(v)
			}
		case "decoder_port":
			c.DecPort = strings.ToUpper(v)
		}
	}
	return c
}

func (c *Config) save() error {
	uid := ""
	if c.UID >= 0 {
		uid = strconv.FormatInt(c.UID, 10)
	}
	text := fmt.Sprintf(`# ezlap.exe settings - edit with Notepad, then restart ezlap.exe
# Your EasyLap transponder number (0 = show every car)
transponder = %s
# Leave empty to find the trackside ESP32 automatically (e.g. COM5)
trackside_port = %s
# Only if you use a USB-serial adapter instead of the ESP32 (e.g. COM6)
adapter_port = %s
# Ignore crossings closer than this many seconds (double reads)
min_lap = %g
# A lap longer than this many seconds starts a new run (pit stop)
max_lap = %g
# auto = listen alongside ZRound when it is running, start the decoder otherwise
# always = never touch the decoder, never = always start it
listen_only = %s
# USB ID of the EasyLap (VID:PID). ezlap.exe lists the USB devices it sees if it can't find it.
decoder_usb_id = %s
# Only if your decoder shows up as a COM port in Device Manager (e.g. COM4)
decoder_port = %s
`, uid, c.BasePort, c.CrsfPort, c.MinLap, c.MaxLap, c.Listen, c.DecID, c.DecPort)
	return os.WriteFile(c.path, []byte(strings.ReplaceAll(text, "\n", "\r\n")), 0644)
}

// ---------------------------------------------------------------------------
// Output to the radio (trackside ESP32 or USB-serial adapter)
// ---------------------------------------------------------------------------

type Output struct {
	cfg  *Config
	mu   sync.Mutex
	port SerialPort
	mode string // "esp32" | "adapter"
	name string
	last *Lap
}

func (o *Output) connected() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.port != nil
}

func (o *Output) drop(why string) {
	o.mu.Lock()
	if o.port != nil {
		o.port.Close()
		o.port = nil
		fmt.Printf("  ! Lost the trackside %s on %s (%s) - looking for it again...\n", o.mode, o.name, why)
	}
	o.mu.Unlock()
}

func (o *Output) write(b []byte) {
	o.mu.Lock()
	p := o.port
	o.mu.Unlock()
	if p == nil {
		return
	}
	if _, err := p.Write(b); err != nil {
		o.drop(err.Error())
	}
}

func (o *Output) SendLap(l Lap) {
	if o.cfg.UID > 0 && int64(l.UID) != o.cfg.UID {
		return
	}
	o.mu.Lock()
	lc := l
	o.last = &lc
	mode := o.mode
	o.mu.Unlock()
	if mode == "esp32" {
		o.write([]byte(fmt.Sprintf("LAP,%d,%d,%d,%d\n", l.UID, l.Num, l.Ms, l.BestMs)))
	} else {
		o.write(crsfFlightMode(fmText(&lc)))
	}
}

// run keeps the output connected for the life of the program
func (o *Output) run() {
	announced := false
	for {
		if !o.connected() {
			var p SerialPort
			var name, mode string
			var err error
			switch {
			case o.cfg.CrsfPort != "":
				mode, name = "adapter", o.cfg.CrsfPort
				p, err = OpenSerial(name, 420000)
			case o.cfg.BasePort != "":
				mode, name = "ESP32", o.cfg.BasePort
				p, err = OpenSerial(name, 115200)
				if err == nil && !probeESP32(p) {
					p.Close()
					err = fmt.Errorf("no answer from ezlap_trackside firmware")
				}
			default:
				mode = "ESP32"
				name, p, err = FindESP32()
			}
			if err != nil {
				if !announced {
					fmt.Printf("  ... Waiting for the trackside %s (%v)\n", mode, err)
					announced = true
				}
				time.Sleep(3 * time.Second)
				continue
			}
			announced = false
			o.mu.Lock()
			o.port, o.name = p, name
			o.mode = strings.ToLower(mode)
			last := o.last
			o.mu.Unlock()
			fmt.Printf("  [OK] Trackside %s connected on %s\n", mode, name)
			if o.mode == "esp32" {
				uid := o.cfg.UID
				if uid < 0 {
					uid = 0
				}
				o.write([]byte(fmt.Sprintf("UID,%d\n", uid)))
				if last != nil {
					o.SendLap(*last)
				}
			}
		}
		// keep-alive: the adapter needs the FM frame refreshed, the ESP32 gets a PING
		o.mu.Lock()
		mode, last, p := o.mode, o.last, o.port
		o.mu.Unlock()
		if p == nil {
			continue
		}
		if mode == "adapter" {
			o.write(crsfFlightMode(fmText(last)))
			time.Sleep(200 * time.Millisecond)
		} else {
			o.write([]byte("PING\n"))
			buf := make([]byte, 256)
			for i := 0; i < 20; i++ { // ~2 s of draining replies
				if _, err := p.Read(buf); err != nil {
					o.drop(err.Error())
					break
				}
			}
		}
	}
}

// probeESP32 sends PING until the ezlap_trackside firmware answers (boards may reset on open)
func probeESP32(p SerialPort) bool {
	deadline := time.Now().Add(3500 * time.Millisecond)
	var got strings.Builder
	buf := make([]byte, 128)
	nextPing := time.Now()
	for time.Now().Before(deadline) {
		if time.Now().After(nextPing) {
			if _, err := p.Write([]byte("PING\n")); err != nil {
				return false
			}
			nextPing = time.Now().Add(400 * time.Millisecond)
		}
		n, err := p.Read(buf)
		if err != nil {
			return false
		}
		got.Write(buf[:n])
		s := got.String()
		if strings.Contains(s, "PONG") || strings.Contains(s, "EZLAP trackside") {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Decoder loop
// ---------------------------------------------------------------------------

func runDecoder(cfg *Config, out *Output, simulate bool, simLap float64) {
	counter := NewLapCounter(uint32(cfg.MinLap*1000), uint32(cfg.MaxLap*1000))
	waitingMsg := false
	for {
		var dec Decoder
		var err error
		switch {
		case simulate:
			dec = NewSimDecoder(cfg, simLap)
		case cfg.DecPort != "":
			dec, err = OpenSerialDecoder(cfg.DecPort)
		default:
			vid, pid, perr := parseUSBID(cfg.DecID)
			if perr != nil {
				err = perr
			} else {
				dec, err = OpenEasyLap(vid, pid)
			}
		}
		if err != nil {
			if !waitingMsg {
				fmt.Printf("  ... Waiting for the EasyLap decoder (%v)\n", err)
				if cfg.DecPort == "" {
					printUSBHelp(cfg)
				}
				waitingMsg = true
			}
			time.Sleep(2 * time.Second)
			continue
		}
		waitingMsg = false
		fmt.Println("  [OK] EasyLap decoder connected")

		parser := &Parser{}
		started := false
		mode := cfg.Listen
		if simulate {
			started = true
		} else if mode == "always" {
			fmt.Println("    listen_only = always: not touching the decoder")
			started = true
		} else if mode == "never" {
			if err := dec.Start(); err != nil {
				fmt.Printf("  ! Could not start the decoder: %v\n", err)
			}
			started = true
		}
		probeUntil := time.Now().Add(2500 * time.Millisecond)
		lastData := time.Now()
		warned := false
		tick := time.NewTicker(500 * time.Millisecond)

	loop:
		for {
			select {
			case data, ok := <-dec.Data():
				if !ok {
					break loop
				}
				lastData = time.Now()
				warned = false
				if !started {
					fmt.Println("    Timing software (ZRound/LiveTime) is already running - listening alongside it")
					started = true
				}
				for _, ev := range parser.Feed(data) {
					if !ev.Passing {
						continue
					}
					lap, ok := counter.Passing(ev.UID, ev.TimeMs)
					if !ok {
						continue
					}
					show(cfg, lap)
					out.SendLap(lap)
				}
			case <-tick.C:
				if !started && time.Now().After(probeUntil) {
					fmt.Println("    No timing software running - starting the decoder myself")
					if err := dec.Start(); err != nil {
						fmt.Printf("  ! Could not start the decoder: %v\n", err)
					}
					started = true
					lastData = time.Now()
				}
				if started && !warned && time.Since(lastData) > 6*time.Second {
					fmt.Println("  ! No data from the decoder for 6 s - check the loop/receiver cable and power")
					warned = true
				}
			}
		}
		tick.Stop()
		dec.Close()
		fmt.Println("  ! EasyLap disconnected - plug it back in")
	}
}

func parseUSBID(s string) (uint16, uint16, error) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), ":")
	if ok {
		v, e1 := strconv.ParseUint(strings.TrimSpace(a), 16, 16)
		p, e2 := strconv.ParseUint(strings.TrimSpace(b), 16, 16)
		if e1 == nil && e2 == nil {
			return uint16(v), uint16(p), nil
		}
	}
	return 0, 0, fmt.Errorf("decoder_usb_id %q in ezlap.ini should look like 10C4:EA80", s)
}

func printUSBHelp(cfg *Config) {
	devs := ListUSBDevices()
	if devs == nil {
		return
	}
	fmt.Printf("    Looking for USB ID %s. USB (HID) devices this PC can see:\n", cfg.DecID)
	if len(devs) == 0 {
		fmt.Println("      (none)")
	}
	for _, d := range devs {
		fmt.Println("      " + d)
	}
	fmt.Println("    If the EasyLap is in this list with another ID, put that ID in ezlap.ini as")
	fmt.Println("    decoder_usb_id (e.g. decoder_usb_id = 10C4:EA81) and restart ezlap.exe.")
	fmt.Println("    If it isn't listed, look in Device Manager: if it is under 'Ports (COM & LPT)',")
	fmt.Println("    set decoder_port = COMx in ezlap.ini instead.")
}

func show(cfg *Config, l Lap) {
	if cfg.UID > 0 && int64(l.UID) != cfg.UID {
		return
	}
	ts := time.Now().Format("15:04:05")
	if l.Num == 0 {
		fmt.Printf("%s  car %-8d START\n", ts, l.UID)
		return
	}
	tag := ""
	if l.Ms == l.BestMs {
		tag = "  * best"
	}
	fmt.Printf("%s  car %-8d lap %3d   %9s   best %s%s\n", ts, l.UID, l.Num, fmtMs(l.Ms), fmtMs(l.BestMs), tag)
}

// ---------------------------------------------------------------------------
// Simulator (no hardware needed): emits real Robitronic frames
// ---------------------------------------------------------------------------

type simDecoder struct{ ch chan []byte }

func NewSimDecoder(cfg *Config, lapS float64) Decoder {
	uid := uint32(2078)
	if cfg.UID > 0 {
		uid = uint32(cfg.UID)
	}
	d := &simDecoder{ch: make(chan []byte, 16)}
	go func() {
		t := uint32(0)
		nextLap := uint32(1000)
		for {
			time.Sleep(100 * time.Millisecond)
			t += 100
			if t%1000 == 0 {
				d.ch <- fakeClock(t)
			}
			if t >= nextLap {
				d.ch <- fakePassing(uid, t)
				jitter := float64(rand.Intn(1200) - 600) // +-0.6 s
				nextLap = t + uint32(lapS*1000+jitter)
			}
		}
	}()
	return d
}

func (d *simDecoder) Data() <-chan []byte { return d.ch }
func (d *simDecoder) Start() error        { return nil }
func (d *simDecoder) Close()              {}

// ---------------------------------------------------------------------------

func askUID(cfg *Config) {
	fmt.Println()
	fmt.Println("  First run: what is your EasyLap transponder number?")
	fmt.Println("  (It is printed on the transponder, or drive one lap and read it below.)")
	fmt.Print("  Type it and press Enter, or just press Enter to show every car: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	if n, err := strconv.ParseInt(line, 10, 64); err == nil && n > 0 {
		cfg.UID = n
	} else {
		cfg.UID = 0
	}
	if err := cfg.save(); err == nil {
		fmt.Printf("  Saved to %s - edit it with Notepad to change.\n\n", cfg.path)
	}
}

func main() {
	simulate := flag.Bool("simulate", false, "fake laps, no decoder needed")
	simLap := flag.Float64("simlap", 18, "simulated lap time in seconds")
	raw := flag.Bool("raw", false, "print the raw data the decoder sends (troubleshooting)")
	flag.Parse()
	rawDump = *raw

	setConsoleTitle("EZLAP - EasyLap to MT12")
	exe, _ := os.Executable()
	cfg := loadConfig(filepath.Join(filepath.Dir(exe), "ezlap.ini"))

	fmt.Printf("EZLAP %s  -  EasyLap lap times to your radio\n", version)
	fmt.Println(strings.Repeat("-", 56))
	if cfg.UID < 0 {
		askUID(cfg)
	} else if _, err := os.Stat(cfg.path); err != nil {
		cfg.save()
	}
	if cfg.UID > 0 {
		fmt.Printf("  Following transponder %d\n", cfg.UID)
	} else {
		fmt.Println("  Showing every car (set 'transponder' in ezlap.ini to follow just yours)")
	}
	if *simulate {
		fmt.Println("  SIMULATION MODE - fake laps, no decoder used")
	}
	fmt.Println()

	out := &Output{cfg: cfg}
	go out.run()
	runDecoder(cfg, out, *simulate, *simLap)
}
