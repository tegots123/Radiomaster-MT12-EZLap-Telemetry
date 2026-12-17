//go:build windows

package main

// COM ports on Windows (kernel32), plus auto-detection of the trackside ESP32.

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procGetCommState    = modKernel32.NewProc("GetCommState")
	procSetCommState    = modKernel32.NewProc("SetCommState")
	procSetCommTimeouts = modKernel32.NewProc("SetCommTimeouts")
	procPurgeComm       = modKernel32.NewProc("PurgeComm")
	modAdvapi32         = syscall.NewLazyDLL("advapi32.dll")
	procRegEnumValueW   = modAdvapi32.NewProc("RegEnumValueW")
)

type dcb struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	wReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	wReserved1 uint16
}

type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

type winSerial struct{ h syscall.Handle }

func OpenSerial(name string, baud uint32) (SerialPort, error) {
	p, _ := syscall.UTF16PtrFromString(`\\.\` + name)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	var d dcb
	d.DCBlength = uint32(unsafe.Sizeof(d))
	procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d)))
	d.BaudRate = baud
	d.ByteSize, d.Parity, d.StopBits = 8, 0, 0
	// fBinary | DTR_CONTROL_ENABLE | RTS_CONTROL_ENABLE (no flow control)
	d.Flags = 1 | 1<<4 | 1<<12
	if r, _, e := procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		syscall.CloseHandle(h)
		return nil, e
	}
	// Read returns at once with what is there, or after 100 ms with nothing
	t := commTimeouts{0xFFFFFFFF, 0xFFFFFFFF, 100, 0, 1000}
	procSetCommTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&t)))
	procPurgeComm.Call(uintptr(h), 0x0004|0x0008) // PURGE_TXCLEAR | PURGE_RXCLEAR
	return &winSerial{h: h}, nil
}

func (s *winSerial) Read(p []byte) (int, error) {
	var n uint32
	err := syscall.ReadFile(s.h, p, &n, nil)
	return int(n), err
}

func (s *winSerial) Write(p []byte) (int, error) {
	var n uint32
	err := syscall.WriteFile(s.h, p, &n, nil)
	if err == nil && int(n) != len(p) {
		err = errors.New("write timeout")
	}
	return int(n), err
}

func (s *winSerial) Close() error { return syscall.CloseHandle(s.h) }

// listCOMPorts reads HKLM\HARDWARE\DEVICEMAP\SERIALCOMM
func listCOMPorts() []string {
	var k syscall.Handle
	key, _ := syscall.UTF16PtrFromString(`HARDWARE\DEVICEMAP\SERIALCOMM`)
	if syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, key, 0, syscall.KEY_READ, &k) != nil {
		return nil
	}
	defer syscall.RegCloseKey(k)
	var ports []string
	for i := 0; ; i++ {
		name := make([]uint16, 256)
		data := make([]uint16, 64)
		nameLen := uint32(len(name))
		dataLen := uint32(len(data) * 2)
		var typ uint32
		r, _, _ := procRegEnumValueW.Call(uintptr(k), uintptr(i),
			uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nameLen)), 0,
			uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&dataLen)))
		if r != 0 {
			break
		}
		if s := syscall.UTF16ToString(data); strings.HasPrefix(strings.ToUpper(s), "COM") {
			ports = append(ports, strings.ToUpper(s))
		}
	}
	sort.Strings(ports)
	return ports
}

// FindESP32 probes every COM port in parallel for the ezlap_trackside firmware
func FindESP32() (string, SerialPort, error) {
	ports := listCOMPorts()
	if len(ports) == 0 {
		return "", nil, errors.New("no COM ports - is the ESP32 plugged in?")
	}
	type hit struct {
		name string
		p    SerialPort
	}
	found := make(chan hit, len(ports))
	var wg sync.WaitGroup
	for _, name := range ports {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			p, err := OpenSerial(name, 115200)
			if err != nil {
				return
			}
			if probeESP32(p) {
				found <- hit{name, p}
				return
			}
			p.Close()
		}(name)
	}
	wg.Wait()
	close(found)
	var best *hit
	for h := range found {
		if best == nil {
			hh := h
			best = &hh
		} else {
			h.p.Close()
		}
	}
	if best == nil {
		return "", nil, errors.New("not found on " + strings.Join(ports, ", "))
	}
	return best.name, best.p, nil
}
