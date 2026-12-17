//go:build windows

package main

// EasyLap access on Windows: CP2110 USB-to-UART chip exposed as a HID device.
// Uses hid.dll / setupapi.dll directly, no drivers or DLLs to ship.
// Two handles are opened: Windows gives every open handle its own copy of the
// input reports, so reading on one handle while writing on the other never
// blocks, and ZRound (if running) keeps receiving everything too.

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const (
	cp2110VID = 0x10C4
	cp2110PID = 0xEA80

	rptUartEnable = 0x41
	rptPurgeFifos = 0x43
	rptUartConfig = 0x50
)

var (
	modHid      = syscall.NewLazyDLL("hid.dll")
	modSetupapi = syscall.NewLazyDLL("setupapi.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procHidDGetHidGuid         = modHid.NewProc("HidD_GetHidGuid")
	procHidDGetAttributes      = modHid.NewProc("HidD_GetAttributes")
	procHidDGetProductString   = modHid.NewProc("HidD_GetProductString")
	procHidDSetFeature         = modHid.NewProc("HidD_SetFeature")
	procHidDGetPreparsedData   = modHid.NewProc("HidD_GetPreparsedData")
	procHidDFreePreparsedData  = modHid.NewProc("HidD_FreePreparsedData")
	procHidPGetCaps            = modHid.NewProc("HidP_GetCaps")
	procSetupDiGetClassDevsW   = modSetupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDevIfaces   = modSetupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetIfaceDetailW = modSetupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyList     = modSetupapi.NewProc("SetupDiDestroyDeviceInfoList")
	procSetConsoleTitleW       = modKernel32.NewProc("SetConsoleTitleW")
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type spDeviceInterfaceData struct {
	cbSize    uint32
	classGUID winGUID
	flags     uint32
	reserved  uintptr
}

type hiddAttributes struct {
	size      uint32
	vendorID  uint16
	productID uint16
	version   uint16
}

type hidpCaps struct {
	usage, usagePage                uint16
	inputLen, outputLen, featureLen uint16
	rest                            [27]uint16
}

func setConsoleTitle(s string) {
	p, _ := syscall.UTF16PtrFromString(s)
	procSetConsoleTitleW.Call(uintptr(unsafe.Pointer(p)))
}

func openHID(path string, access uint32) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	return syscall.CreateFile(p, access,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
}

type hidDev struct {
	path    string
	vid     uint16
	pid     uint16
	product string
}

// enumHID lists every HID device that is plugged in
func enumHID() ([]hidDev, error) {
	if err := modHid.Load(); err != nil {
		return nil, err
	}
	var g winGUID
	procHidDGetHidGuid.Call(uintptr(unsafe.Pointer(&g)))
	const digcfPresent, digcfDeviceInterface = 0x02, 0x10
	devs, _, callErr := procSetupDiGetClassDevsW.Call(uintptr(unsafe.Pointer(&g)), 0, 0,
		digcfPresent|digcfDeviceInterface)
	if syscall.Handle(devs) == syscall.InvalidHandle {
		return nil, callErr
	}
	defer procSetupDiDestroyList.Call(devs)

	detailCb := uint32(8) // sizeof(SP_DEVICE_INTERFACE_DETAIL_DATA_W) on 64-bit
	if unsafe.Sizeof(uintptr(0)) == 4 {
		detailCb = 6
	}
	var out []hidDev
	for i := 0; ; i++ {
		var ifd spDeviceInterfaceData
		ifd.cbSize = uint32(unsafe.Sizeof(ifd))
		r, _, _ := procSetupDiEnumDevIfaces.Call(devs, 0, uintptr(unsafe.Pointer(&g)),
			uintptr(i), uintptr(unsafe.Pointer(&ifd)))
		if r == 0 {
			break
		}
		var need uint32
		procSetupDiGetIfaceDetailW.Call(devs, uintptr(unsafe.Pointer(&ifd)), 0, 0,
			uintptr(unsafe.Pointer(&need)), 0)
		if need < 8 {
			continue
		}
		buf := make([]uint16, need/2+2)
		*(*uint32)(unsafe.Pointer(&buf[0])) = detailCb
		r, _, _ = procSetupDiGetIfaceDetailW.Call(devs, uintptr(unsafe.Pointer(&ifd)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(need), 0, 0)
		if r == 0 {
			continue
		}
		path := syscall.UTF16ToString(buf[2:])

		h, err := openHID(path, 0) // attributes only, no access rights needed
		if err != nil {
			continue
		}
		var attr hiddAttributes
		attr.size = uint32(unsafe.Sizeof(attr))
		ok, _, _ := procHidDGetAttributes.Call(uintptr(h), uintptr(unsafe.Pointer(&attr)))
		name := make([]uint16, 128)
		procHidDGetProductString.Call(uintptr(h), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2))
		syscall.CloseHandle(h)
		if ok != 0 {
			out = append(out, hidDev{path, attr.vendorID, attr.productID, syscall.UTF16ToString(name)})
		}
	}
	return out, nil
}

// ListUSBDevices describes the HID devices Windows can see, for troubleshooting
func ListUSBDevices() []string {
	devs, err := enumHID()
	if err != nil {
		return []string{"(could not list USB devices: " + err.Error() + ")"}
	}
	seen := map[string]bool{}
	var lines []string
	for _, d := range devs {
		l := fmt.Sprintf("%04X:%04X  %s", d.vid, d.pid, d.product)
		if d.vid == 0x10C4 {
			l += "   <-- Silicon Labs chip, very likely the EasyLap"
		}
		if !seen[l] {
			seen[l] = true
			lines = append(lines, l)
		}
	}
	return lines
}

// findHIDPath returns the device path of the first HID device with vid:pid
func findHIDPath(vid, pid uint16) (string, error) {
	devs, err := enumHID()
	if err != nil {
		return "", err
	}
	for _, d := range devs {
		if d.vid == vid && d.pid == pid {
			return d.path, nil
		}
	}
	// Not found by ID: accept any Silicon Labs CP2110 (EasyLaps ship with different product IDs)
	for _, d := range devs {
		if d.vid == 0x10C4 && strings.Contains(strings.ToUpper(d.product), "CP2110") {
			fmt.Printf("    Using CP2110 found at USB ID %04X:%04X\n", d.vid, d.pid)
			return d.path, nil
		}
	}
	return "", fmt.Errorf("no USB device %04X:%04X", vid, pid)
}

type easyLap struct {
	rd, wr   syscall.Handle
	inLen    int
	outLen   int
	featLen  int
	ch       chan []byte
	capsText string
}

func OpenEasyLap(vid, pid uint16) (Decoder, error) {
	path, err := findHIDPath(vid, pid)
	if err != nil {
		return nil, err
	}
	rw := uint32(syscall.GENERIC_READ | syscall.GENERIC_WRITE)
	rd, err := openHID(path, rw)
	if err != nil {
		return nil, fmt.Errorf("found it but could not open it: %v", err)
	}
	wr, err := openHID(path, rw)
	if err != nil {
		syscall.CloseHandle(rd)
		return nil, fmt.Errorf("found it but could not open it: %v", err)
	}
	d := &easyLap{rd: rd, wr: wr, inLen: 64, outLen: 64, featLen: 64, ch: make(chan []byte, 64)}

	var pp uintptr
	if r, _, _ := procHidDGetPreparsedData.Call(uintptr(rd), uintptr(unsafe.Pointer(&pp))); r != 0 {
		var caps hidpCaps
		procHidPGetCaps.Call(pp, uintptr(unsafe.Pointer(&caps)))
		procHidDFreePreparsedData.Call(pp)
		if caps.inputLen > 0 {
			d.inLen = int(caps.inputLen)
		}
		if caps.outputLen > 0 {
			d.outLen = int(caps.outputLen)
		}
		if caps.featureLen > 0 {
			d.featLen = int(caps.featureLen)
		}
		d.capsText = fmt.Sprintf("report sizes in/out/feature = %d/%d/%d bytes, usage page %04X",
			caps.inputLen, caps.outputLen, caps.featureLen, caps.usagePage)
	}
	if rawDump {
		name := ""
		if devs, err := enumHID(); err == nil {
			for _, dv := range devs {
				if dv.path == path {
					name = dv.product
				}
			}
		}
		fmt.Printf("    [raw] device %04X:%04X %q, %s\n", vid, pid, name, d.capsText)
	}
	go d.reader()
	return d, nil
}

func (d *easyLap) reader() {
	defer close(d.ch)
	buf := make([]byte, d.inLen)
	for {
		var n uint32
		if err := syscall.ReadFile(d.rd, buf, &n, nil); err != nil || n == 0 {
			return
		}
		if rawDump {
			fmt.Printf("    [raw] %s\n", hexTrim(buf[:n]))
		}
		cnt := int(buf[0]) // CP2110: report ID = number of UART bytes
		if cnt >= 1 && cnt <= 63 && cnt+1 <= int(n) {
			d.ch <- append([]byte(nil), buf[1:1+cnt]...)
		} else if n > 1 {
			// not CP2110-style: pass everything after the report ID on;
			// the parser skips padding and re-syncs on frame boundaries
			d.ch <- append([]byte(nil), buf[1:n]...)
		}
	}
}

func (d *easyLap) Data() <-chan []byte { return d.ch }

func (d *easyLap) setFeature(report []byte) error {
	buf := make([]byte, d.featLen)
	copy(buf, report)
	r, _, err := procHidDSetFeature.Call(uintptr(d.wr), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r&0xFF == 0 {
		return err
	}
	return nil
}

func (d *easyLap) Start() error {
	// CP2110 set-up: 38400 baud (big endian), no parity, no flow control, 8 data bits, 1 stop bit.
	// Decoders that are not CP2110-based reject this; the start command is still sent below.
	var setupErr error
	if err := d.setFeature([]byte{rptUartConfig, 0x00, 0x00, 0x96, 0x00, 0x00, 0x00, 0x03, 0x00}); err != nil {
		setupErr = fmt.Errorf("UART config: %v", err)
	} else {
		d.setFeature([]byte{rptUartEnable, 0x01})
		d.setFeature([]byte{rptPurgeFifos, 0x03})
	}
	var n uint32
	buf := make([]byte, d.outLen)
	buf[0] = byte(len(robitronicInit))
	copy(buf[1:], robitronicInit)
	werr := syscall.WriteFile(d.wr, buf, &n, nil)
	if rawDump {
		fmt.Printf("    [raw] sent start command (CP2110 style): err=%v\n", werr)
	}
	if setupErr != nil {
		if werr != nil {
			return fmt.Errorf("%v; start command: %v", setupErr, werr)
		}
		return fmt.Errorf("%v (start command sent anyway)", setupErr)
	}
	return werr
}

func (d *easyLap) Close() {
	syscall.CloseHandle(d.rd)
	syscall.CloseHandle(d.wr)
}
