//go:build !windows

package main

// Stubs so the program builds (and -simulate runs) on Linux/macOS for testing.
// The real hardware code is Windows-only.

import "errors"

var errWindowsOnly = errors.New("hardware access is only built for Windows")

func setConsoleTitle(string) {}

func OpenEasyLap(uint16, uint16) (Decoder, error)   { return nil, errWindowsOnly }
func ListUSBDevices() []string                      { return nil }
func OpenSerial(string, uint32) (SerialPort, error) { return nil, errWindowsOnly }
func FindESP32() (string, SerialPort, error)        { return "", nil, errWindowsOnly }
