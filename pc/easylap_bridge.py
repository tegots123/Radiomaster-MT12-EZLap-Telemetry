#!/usr/bin/env python3
"""
EasyLap -> MT12 bridge, PC side.

Reads passings from a Kyosho/EZ EasyLap USB decoder (CP2110 USB-HID chip,
Robitronic serial protocol) and works out lap times per transponder. Each
lap goes into a trackside ELRS receiver as CRSF "flight mode" telemetry,
either through an ESP32 (--base) or a USB-serial adapter (--crsf). That
receiver is bound to the MT12's external ELRS module.

Usage examples:
  python easylap_bridge.py --list                          # show HID devices
  python easylap_bridge.py                                 # decoder only, print laps
  python easylap_bridge.py --base COM5 --uid 2078          # decoder -> ESP32 -> receiver
  python easylap_bridge.py --crsf COM6 --uid 2078          # decoder -> adapter -> receiver
  python easylap_bridge.py --simulate --base COM5          # fake laps, no decoder
  python easylap_bridge.py --simulate                      # fake laps, print only

Requires: pip install hidapi pyserial
"""

import argparse
import random
import sys
import time

# ---------------------------------------------------------------------------
# CP2110 (Silicon Labs USB-to-UART over HID), see Silicon Labs AN434
# ---------------------------------------------------------------------------
CP2110_VID = 0x10C4
CP2110_PID = 0xEA80

RPT_UART_ENABLE = 0x41   # feature: [0x41, 1] = enable UART
RPT_PURGE_FIFOS = 0x43   # feature: [0x43, 3] = purge TX+RX
RPT_UART_CONFIG = 0x50   # feature: [0x50, baud(4, big-endian), parity, flow, databits, stopbits]

ROBITRONIC_BAUD = 38400
ROBITRONIC_INIT = bytes([0x03, 0xB9, 0x01])  # PC -> decoder: start streaming


class CP2110:
    def __init__(self, vid=CP2110_VID, pid=CP2110_PID, path=None):
        import hid  # from the 'hidapi' package
        self.dev = hid.device()
        if path:
            self.dev.open_path(path)
        else:
            self.dev.open(vid, pid)
        self.dev.set_nonblocking(False)

    def configure(self, baud):
        b = baud.to_bytes(4, "big")
        # parity none(0), flow none(0), 8 data bits(3), 1 stop bit(0)
        self.dev.send_feature_report([RPT_UART_CONFIG, *b, 0x00, 0x00, 0x03, 0x00])
        self.dev.send_feature_report([RPT_UART_ENABLE, 0x01])
        self.dev.send_feature_report([RPT_PURGE_FIFOS, 0x03])

    def write(self, data: bytes):
        # Interrupt OUT report: report ID = number of data bytes (1..63)
        for i in range(0, len(data), 63):
            chunk = data[i:i + 63]
            self.dev.write([len(chunk), *chunk])

    def read(self, timeout_ms=200) -> bytes:
        rpt = self.dev.read(64, timeout_ms)
        if not rpt:
            return b""
        n = rpt[0]
        if 1 <= n <= 63:
            return bytes(rpt[1:1 + n])
        return b""  # not a data report

    def close(self):
        self.dev.close()


def list_hid():
    import hid
    for d in hid.enumerate():
        tag = "  <-- CP2110 (likely EasyLap)" if (d["vendor_id"], d["product_id"]) == (CP2110_VID, CP2110_PID) else ""
        print(f"{d['vendor_id']:04x}:{d['product_id']:04x}  {d.get('manufacturer_string')!s:20} "
              f"{d.get('product_string')!s:30} path={d['path']!r}{tag}")


# ---------------------------------------------------------------------------
# Robitronic protocol parser
#   Car detected (13 bytes): len=0x0D, chk, 0x84, uid(4, LE), time_ms(4, LE), hits, strength
#   Timestamp    (11 bytes): len=0x0B, chk, 0x83, time_ms(4, LE), 4 unknown bytes
# The checksum algorithm is not publicly documented, so frames are validated
# by length + type + sanity checks and re-synced byte by byte if they fail.
# ---------------------------------------------------------------------------
FRAME_TYPES = {0x0D: 0x84, 0x0B: 0x83}


class RobitronicParser:
    def __init__(self):
        self.buf = bytearray()
        self.bad_bytes = 0

    def feed(self, data: bytes):
        """Yield ('passing', uid, time_ms, hits, strength) or ('clock', time_ms)."""
        self.buf.extend(data)
        while self.buf:
            length = self.buf[0]
            if length not in FRAME_TYPES:
                self.buf.pop(0)
                self.bad_bytes += 1
                continue
            if len(self.buf) < 3:
                return
            if self.buf[2] != FRAME_TYPES[length]:
                self.buf.pop(0)
                self.bad_bytes += 1
                continue
            if len(self.buf) < length:
                return
            frame = bytes(self.buf[:length])
            del self.buf[:length]
            if frame[2] == 0x84:
                uid = int.from_bytes(frame[3:7], "little")
                t = int.from_bytes(frame[7:11], "little")
                yield ("passing", uid, t, frame[11], frame[12])
            else:
                t = int.from_bytes(frame[3:7], "little")
                yield ("clock", t)


# ---------------------------------------------------------------------------
# Lap logic
# ---------------------------------------------------------------------------
class LapCounter:
    def __init__(self, min_lap_ms=3000, max_lap_ms=120000):
        self.min_lap = min_lap_ms
        self.max_lap = max_lap_ms
        self.cars = {}  # uid -> dict(last_t, lap, best)

    def passing(self, uid, t):
        """Return (lap, lap_ms, best_ms) or None if the passing should be ignored."""
        car = self.cars.get(uid)
        if car is None:
            self.cars[uid] = {"last_t": t, "lap": 0, "best": 0}
            return (0, 0, 0)  # first crossing: timing starts
        dt = (t - car["last_t"]) & 0xFFFFFFFF
        if dt < self.min_lap:
            return None  # double read of the same crossing
        car["last_t"] = t
        if dt > self.max_lap:
            # Too long: treat as a new run (pit stop, battery change...)
            car["lap"], car["best"] = 0, 0
            return (0, 0, 0)
        car["lap"] += 1
        if car["best"] == 0 or dt < car["best"]:
            car["best"] = dt
        return (car["lap"], dt, car["best"])


# ---------------------------------------------------------------------------
# Output to the base ESP32
# ---------------------------------------------------------------------------
class Base:
    """Trackside ESP32 running ezlap_trackside.ino (USB serial, text lines)."""

    def __init__(self, port, uid=None):
        self.ser = None
        if port:
            import serial  # pyserial
            self.ser = serial.Serial(port, 115200, timeout=0)
            time.sleep(2.0)  # many ESP32 boards reset when the port opens
            self.ser.write(f"UID,{uid or 0}\n".encode())

    def send_lap(self, uid, lap, lap_ms, best_ms):
        line = f"LAP,{uid},{lap},{lap_ms},{best_ms}\n"
        if self.ser:
            self.ser.write(line.encode())
            # echo anything the base prints, for debugging
            echo = self.ser.read(256)
            if echo:
                sys.stdout.write("  [base] " + echo.decode(errors="replace"))


def crsf_crc8(data: bytes) -> int:
    crc = 0
    for b in data:
        crc ^= b
        for _ in range(8):
            crc = ((crc << 1) ^ 0xD5) & 0xFF if crc & 0x80 else (crc << 1) & 0xFF
    return crc


def crsf_flight_mode(text: str) -> bytes:
    payload = text[:15].encode("ascii", "replace") + b"\x00"
    body = bytes([0x21]) + payload
    return bytes([0xC8, len(body) + 1]) + body + bytes([crsf_crc8(body)])


def fm_text(lap, lap_ms):
    if lap is None:
        return "EZ WAIT"
    if lap == 0:
        return "L0 START"
    return f"L{lap} {lap_ms // 1000}.{lap_ms % 1000:03d}"


class CrsfDirect:
    """Drive the trackside ELRS receiver straight from a USB-serial adapter
    (no ESP32). The adapter must support 420000 baud (FTDI, CP2102N...)."""

    def __init__(self, port, uid=None):
        import serial
        import threading
        self.ser = serial.Serial(port, 420000, timeout=0)
        self.uid = uid
        self.text = fm_text(None, 0)
        self.lock = threading.Lock()
        threading.Thread(target=self._loop, daemon=True).start()

    def _loop(self):
        while True:
            with self.lock:
                frame = crsf_flight_mode(self.text)
            self.ser.write(frame)
            self.ser.reset_input_buffer()  # ignore RC channels from the receiver
            time.sleep(0.2)

    def send_lap(self, uid, lap, lap_ms, best_ms):
        if self.uid is not None and uid != self.uid:
            return
        with self.lock:
            self.text = fm_text(lap, lap_ms)
        self.ser.write(crsf_flight_mode(self.text))


def fmt(ms):
    return f"{ms // 1000}.{ms % 1000:03d}"


def report(uid, lap, lap_ms, best_ms, only_uid):
    if only_uid is not None and uid != only_uid:
        return
    if lap == 0:
        print(f"[{uid:>7}] START (first crossing)")
    else:
        best_tag = "  ** BEST **" if lap_ms == best_ms else ""
        print(f"[{uid:>7}] lap {lap:>3}  {fmt(lap_ms):>8}  best {fmt(best_ms)}{best_tag}")


def run_decoder(args, counter, base):
    try:
        dev = CP2110(path=args.path.encode() if args.path else None,
                     vid=args.vid, pid=args.pid)
    except OSError as e:
        sys.exit(f"Could not open the EasyLap ({e}).\n"
                 + ("ZRound may be holding it exclusively - shared mode won't work on this PC."
                    if args.shared else "Is ZRound/LiveTime running? Close it, or use --shared."))
    if args.shared:
        # ZRound owns the decoder: don't reconfigure it or send the start command
        print("Shared mode: listening alongside ZRound (start ZRound first).")
    else:
        dev.configure(ROBITRONIC_BAUD)
        dev.write(ROBITRONIC_INIT)
    print("EasyLap opened, waiting for passings... (Ctrl+C to stop)")
    parser = RobitronicParser()
    last_clock = time.time()
    try:
        while True:
            data = dev.read(250)
            if args.raw and data:
                print("raw:", data.hex(" "))
            for ev in parser.feed(data):
                if ev[0] == "clock":
                    last_clock = time.time()
                    continue
                _, uid, t, hits, strength = ev
                if args.verbose:
                    print(f"  passing uid={uid} t={t} hits={hits} strength={strength}")
                res = counter.passing(uid, t)
                if res:
                    report(uid, *res, args.uid)
                    base.send_lap(uid, *res)
            if time.time() - last_clock > 5:
                print("  (no clock packets from decoder for 5 s - check USB / power)")
                last_clock = time.time()
    finally:
        dev.close()


def run_simulator(args, counter, base):
    uid = args.uid if args.uid is not None else 2078
    print(f"Simulating transponder {uid}, laps around {args.sim_lap:.1f} s (Ctrl+C to stop)")
    t = 0
    first = True
    while True:
        lap_s = 0 if first else max(3.5, random.gauss(args.sim_lap, 0.6))
        first = False
        time.sleep(lap_s / args.sim_speed)
        t += int(lap_s * 1000)
        res = counter.passing(uid, t)
        if res:
            report(uid, *res, None)
            base.send_lap(uid, *res)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--list", action="store_true", help="list HID devices and exit")
    out = ap.add_mutually_exclusive_group()
    out.add_argument("--base", help="serial port of the trackside ESP32 (e.g. COM5 or /dev/ttyUSB0)")
    out.add_argument("--crsf", help="serial port of a USB-serial adapter wired straight to the trackside ELRS receiver")
    ap.add_argument("--uid", type=int, help="your transponder ID: only this car is shown on the radio")
    ap.add_argument("--min-lap", type=float, default=3.0, help="ignore crossings closer than this (s)")
    ap.add_argument("--max-lap", type=float, default=120.0, help="longer than this starts a new run (s)")
    ap.add_argument("--vid", type=lambda s: int(s, 16), default=CP2110_VID)
    ap.add_argument("--pid", type=lambda s: int(s, 16), default=CP2110_PID)
    ap.add_argument("--path", help="open the HID device by path instead of VID/PID")
    ap.add_argument("--shared", action="store_true",
                    help="listen-only: run alongside ZRound (start ZRound first)")
    ap.add_argument("--raw", action="store_true", help="print raw bytes from the decoder")
    ap.add_argument("-v", "--verbose", action="store_true")
    ap.add_argument("--simulate", action="store_true", help="generate fake laps, no decoder needed")
    ap.add_argument("--sim-lap", type=float, default=18.0, help="simulated average lap (s)")
    ap.add_argument("--sim-speed", type=float, default=1.0, help="simulation speed-up factor")
    args = ap.parse_args()

    if args.list:
        list_hid()
        return

    counter = LapCounter(int(args.min_lap * 1000), int(args.max_lap * 1000))
    base = CrsfDirect(args.crsf, args.uid) if args.crsf else Base(args.base, args.uid)
    try:
        if args.simulate:
            run_simulator(args, counter, base)
        else:
            run_decoder(args, counter, base)
    except KeyboardInterrupt:
        print("\nStopped.")


if __name__ == "__main__":
    main()
