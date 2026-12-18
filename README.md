# EasyLap → RadioMaster MT12 lap times (DIY)

Your EasyLap lap times on a RadioMaster MT12: a custom lap screen (latest laps, best, average),
a voice callout for each lap and a CSV log on the SD card. Works alongside ZRound.

**Download:** [`bin/ezlap.exe`](bin/ezlap.exe) (Windows, nothing to install). Everything else is in this repository.

**Tested with:** RadioMaster MT12 (internal 4-in-1 + external ELRS module), Seeed XIAO ESP32-C6
(trackside and radio side), HappyModel EP2 receiver, Kyosho/EZ EasyLap decoder, stock EdgeTX with
`ezlap.lua` and the [EdgeTX MT12 Surface](https://github.com/tegots123/EdgeTX-MT12-Surface) firmware.

## How the lap times get to the radio

`ezlap.exe` on a laptop reads the EasyLap decoder and passes each lap to a trackside box. From there
the MT12 gets it one of three ways:

| | Trackside | On the radio | Use it when |
|---|---|---|---|
| **A** | XIAO ESP32 + ELRS receiver (EP2) | the MT12's external ELRS module: each lap arrives as the **FM** telemetry sensor | the car doesn't need that module's telemetry (e.g. it runs on the internal 4-in-1) |
| **B** | USB-serial adapter + ELRS receiver | the same as A | as A, without an ESP32 |
| **C** | XIAO ESP32 (ESP-NOW, the ESP32's own 2.4 GHz radio) | a second XIAO on the MT12's **AUX** port | the car runs ELRS and keeps its own telemetry (battery, link quality) |

The trackside XIAO sends every lap both ways at once (to an EP2 if one is connected, and over
ESP-NOW), so models that use A and models that use C can share one trackside.

Two kinds of radio firmware read the laps:

- **Stock EdgeTX** with the `ezlap.lua` telemetry script ([section 5](#5-lap-screen-on-the-radio-stock-edgetx-ezlaplua)):
  it reads the FM sensor (A, B) or the internal AUX1 header (C).
- **[EdgeTX MT12 Surface](https://github.com/tegots123/EdgeTX-MT12-Surface)**, an EdgeTX fork for the MT12 made for RC
  cars ([section 5b](#5b-with-the-edgetx-mt12-surface-firmware-no-lua-script)): it reads the laps itself, with
  no script, and picks the way per model (Lap source: Auto, AUX port, Telemetry or Lap button). For C,
  the XIAO just plugs into the AUX socket on the side of the radio.

### Options A and B: ELRS telemetry

```
EasyLap decoder ──USB──> laptop (ezlap.exe)
                              │ USB
                              ▼
                 ESP32  or  USB-serial adapter
                              │ CRSF serial (420000 baud)
                              ▼
                 trackside ELRS receiver (EP2 or similar)
                              │ ELRS telemetry (2.4 GHz)
                              ▼
MT12 ── external ELRS module (lap times) ──> ezlap.lua or EdgeTX MT12 Surface
     └─ internal 4-in-1, Futaba TFH-SR ──> R334SBS in the car (steering/throttle)
```

In this setup the car is driven by the internal 4-in-1 in **T-FHSS SR**, which has no telemetry of its own.
The external ELRS module is used only to receive lap times from a second ELRS receiver
next to the laptop. The PC writes each lap into that receiver as CRSF "flight mode" text
(`L12 23.456`). The MT12 sees it as the **FM** sensor, and the radio builds the lap screen from it.
Option C is drawn in [section 3b](#3b-option-c-lap-times-through-the-mt12s-aux-port-keeps-car-telemetry).

---

## 1. Parts

| Part | Notes |
|---|---|
| EasyLap decoder + transponder | |
| Windows laptop | runs `ezlap.exe`, nothing to install |
| Any small ELRS 2.4 GHz receiver | **A, B:** EP1/EP2 or similar, one with RX/TX pads (CRSF) |
| **Either** an ESP32 board | **A, C:** Seeed XIAO ESP32-C6 (tested) or ESP32-C3 SuperMini |
| **or** a USB-serial adapter that can do 420000 baud | **B:** FTDI FT232R or CP2102N. Cheap CH340 adapters may not manage it |
| A second Seeed XIAO ESP32-C6 | **C:** the radio-side ESP32 on the MT12's AUX port |

## 2. Radio setup for A and B (MT12)

1. **Internal RF:** whatever drives your car, e.g. MULTI › Futaba › TFH-SR bound to an R334SBS.
   This needs a Multiprotocol build with T-FHSS for the 128 KB STM32. Use the **surface/full** build;
   the AIR builds leave out T-FHSS Surface and SR.
2. **External RF:** CRSF (your ELRS module), in the **same model**. Both modules stay on.
3. In the ELRS Lua script for the external module:
   - Telemetry Ratio: anything except *Off* (Std is fine)
   - TX Power: lowest (10–25 mW). The receiver is only a few metres away, and full power just adds noise next to your car's link.
4. Bind the trackside ELRS receiver to the external module (binding phrase or bind button).

> The MT12 accepts telemetry from the external module while the internal 4-in-1 is running (tested).
> Quick check: power the trackside receiver and run **Model › Telemetry › Discover new**.
> ELRS sensors such as 1RSS and RQly appear while the car still drives normally.

## 3. Trackside receiver wiring (A and B)

### Option A: ESP32 (`firmware/ezlap_trackside`)

**Seeed XIAO ESP32-C6 + HappyModel EP2:**

| XIAO ESP32-C6 | EP2 |
|---|---|
| D6 (TX) | **RX** pad |
| D7 (RX) | TX pad (optional) |
| 5V | 5V |
| GND | GND |

(ESP32-C3 SuperMini or other boards: TX = GPIO4, RX = GPIO3.)

Flash `ezlap_trackside.ino` with the Arduino IDE: board package *esp32 by Espressif* (core 3.x),
board **XIAO_ESP32C6**, *USB CDC On Boot: Enabled*. The sketch picks the right pins for XIAO boards
by itself. The serial monitor at 115200 should show `EZLAP trackside ready`.

The EP2 must run the same major ELRS version as your external module (e.g. both 3.x), and its
serial protocol must be CRSF (the default).

### Option B: USB-serial adapter, no ESP32

| Adapter | ELRS receiver |
|---|---|
| TX | **RX** pad |
| 5V | 5V |
| GND | GND |

Then set `adapter_port = COM6` (your adapter's port) in `ezlap.ini`. An adapter can't be found automatically like the ESP32.

In both cases the receiver's serial protocol must be **CRSF** (the default on EP receivers).

## 3b. Option C: lap times through the MT12's AUX port (keeps car telemetry)

An ELRS link carries telemetry from only one receiver. If your car runs ELRS on the external module,
the trackside EP2 and the car receiver would collide. Option C skips ELRS for the lap times entirely:

```
EasyLap → laptop (ezlap.exe) → XIAO trackside ──ESP-NOW (WiFi radio)──> XIAO on the MT12's AUX port
                                                                               │ serial (115200)
                                                                               ▼
                                                             ezlap.lua or EdgeTX MT12 Surface reads the laps
Car: its own ELRS receiver on the external module, with full telemetry (battery, link quality)
```

> **The MT12 has two different "AUX" connections.** Which one the radio-side XIAO goes on depends on
> the radio's firmware:
> - **The AUX socket** on the side of the radio (3 pins: S, +, −; RadioMaster's quick start guide
>   calls it the *AUX Port*). EdgeTX uses it as a servo-test PWM output: its S pin is not a serial
>   port, so **stock EdgeTX and `ezlap.lua` can't read it**. The
>   [EdgeTX MT12 Surface](https://github.com/tegots123/EdgeTX-MT12-Surface) firmware reads it in software (section 5b).
> - **AUX1**, EdgeTX's serial port: a 4-pin 1.25 mm (MX1.25) header on the main board, inside the
>   radio (it also takes the optional Bluetooth module). *SYS › Hardware › Serial port: AUX1* sets
>   this one up.

1. **Trackside XIAO:** flash the current `firmware/ezlap_trackside` sketch. It broadcasts every lap over
   ESP-NOW (and still feeds an EP2 if one is connected; with Option C the EP2 isn't needed).
2. **Radio-side ESP32** (a second XIAO ESP32-C6): flash `firmware/ezlap_radio`. Its TX pin is
   `AUX_TX_PIN` in the sketch (D6 by default).
3. **Wire it**, depending on the radio's firmware:

   **EdgeTX MT12 Surface: the AUX socket.** No tools, the radio stays closed, and no radio setting is needed:

   | XIAO ESP32-C6 | MT12 AUX socket |
   |---|---|
   | TX (`AUX_TX_PIN`) | **S** (a 1 kΩ resistor in series is good insurance) |
   | 5V/VBUS | **+** (5 V from the radio; don't power the XIAO from USB at the same time) |
   | GND | **−** |

   Tested on an MT12: laps, **NO LINK**, and the XIAO running on the socket's 5 V. The XIAO keeps its
   Wi-Fi on, so the radio's battery runs down faster while it is plugged in.

   **Stock EdgeTX with `ezlap.lua`: the internal AUX1 header.** Open the radio, wire the XIAO to the
   header, and set SYS › Hardware › Serial port: **AUX1 = LUA**:

   | XIAO ESP32-C6 | MT12 AUX1 header (inside) |
   |---|---|
   | TX (`AUX_TX_PIN`) | **RX** (radio input) |
   | RX (`AUX_RX_PIN`) | TX (optional) |
   | GND | GND |
   | 5V/VBUS **or** 3V3 | the header's power pin, matching its voltage (or power the XIAO from its own USB) |

   > ⚠️ **Measure the header first.** This guide doesn't give a confirmed pinout for it. Use a
   > multimeter to find GND, the power pin and its voltage. The data pins are 3.3 V logic. Never feed
   > more than 5 V into the XIAO's 5V pin, and never connect both 5V and 3V3.

4. **Lap screen:** with stock EdgeTX, the current `ezlap.lua` reads AUX1 automatically. It uses the FM
   sensor only when nothing arrives on AUX1. The top bar shows **NO LINK** when the radio-side XIAO
   hears nothing from the trackside for 3 s. With EdgeTX MT12 Surface, see section 5b.

Troubleshooting: type `INFO` in the Arduino Serial Monitor of either XIAO. On the trackside, *ESP-NOW packets sent*
should rise. On the radio side, *packets received* and *lines sent* should rise.

## 4. PC: ezlap.exe (plug and play)

Copy `ezlap.exe` (from `bin/`) to any Windows laptop (a USB stick is fine). There's nothing to install and no Python needed.

1. Plug in the EasyLap and the trackside ESP32 (in any order, at any time).
2. Double-click `ezlap.exe`.
3. **First run only:** type your transponder number and press Enter. It's saved in `ezlap.ini` next to the exe.

That's it. ezlap.exe:

- **finds the EasyLap by itself**: any decoder with a Silicon Labs CP2110 chip, whatever its USB ID
  (EasyLaps ship with different IDs, e.g. 10C4:EA80 or 10C4:86B9), and reconnects if it's unplugged.
- **finds the trackside ESP32 by itself:** it tries every COM port and keeps the one that answers. You never need to know the COM number.
- **works with or without ZRound.** If ZRound/LiveTime is already reading the decoder, ezlap.exe just listens
  alongside it and never sends the decoder anything. If nothing else is running, it starts the decoder itself.
- shows each of your laps in its window and sends them to the radio.

Windows may show "Windows protected your PC" the first time, because the exe isn't code-signed.
Click **More info › Run anyway**.

### ezlap.ini

Created on first run next to the exe. Edit it with Notepad, then restart ezlap.exe.

| Setting | Meaning |
|---|---|
| `transponder` | your transponder number (0 = show every car) |
| `trackside_port` | leave empty for auto-detect, or force a port, e.g. `COM5` |
| `adapter_port` | only for Option B (USB-serial adapter) |
| `min_lap` / `max_lap` | seconds: ignore double reads / start a new run after a pit stop |
| `listen_only` | `auto` (default), `always` (never touch the decoder), `never` (always start it) |
| `decoder_usb_id` | USB ID of the decoder (VID:PID). Default `10C4:EA80`; any CP2110 is found anyway |
| `decoder_port` | only if your decoder shows up as a COM port in Device Manager, e.g. `COM4` |

If ezlap.exe can't find the decoder, it prints every USB device it can see. The EasyLap is the
*CP2110 HID USB-to-UART Bridge* line, marked "Silicon Labs". Don't pick other devices such as a
Logitech "USB Receiver" (046D:xxxx): that's a mouse/keyboard dongle.

**Troubleshooting:** `.\ezlap.exe -raw` prints which device it opened and every raw message the
decoder sends. (In PowerShell, programs in the current folder need `.\` in front of the name.)

### Using it with ZRound

Start ZRound first, then ezlap.exe. You should see *"Timing software is already running - listening
alongside it"*. Drive a lap and check it appears in **both**. If ezlap.exe can't open the EasyLap while
ZRound runs, or ZRound starts missing laps, then ZRound needs the decoder to itself on that PC.

### Test without the decoder

Open a Command Prompt in the folder and run `ezlap.exe -simulate` (in PowerShell: `.\ezlap.exe -simulate`).
It makes fake laps about every 18 s (`-simlap 10` for 10 s laps) and sends them to the radio through
the trackside ESP32. If the radio stays on `EZ WAIT`, look for *[OK] Trackside … connected* in the
ezlap.exe window; if it isn't there, unplug the trackside ESP32 and plug it back in.

### Python version (fallback)

`pc/easylap_bridge.py` does the same job on macOS/Linux or for debugging (`--raw` prints the decoder's bytes):
`pip install hidapi pyserial`, then e.g. `python pc/easylap_bridge.py --base COM5 --uid 2078 --shared`.

## 5. Lap screen on the radio (stock EdgeTX: ezlap.lua)

1. Copy `radio/SCRIPTS/TELEMETRY/ezlap.lua` to the SD card at `/SCRIPTS/TELEMETRY/`.
   Keep the name exactly `ezlap.lua`. A renamed copy such as `ezlap (1).lua` may not show up on the radio.
2. **Model › Telemetry › Discover new**. An **FM** sensor appears, showing `EZ WAIT`. (Option C needs
   no sensor: the script reads AUX1 by itself.)
3. **MDL › DISPLAY**: set Screen 1 to **Script › ezlap**.
4. On the main screen, press **TELE**.

```
████████████████████████████████████████████
█ MY TRUCK         12 LAPS            17:24 █   model name | laps | clock
████████████████████████████████████████████
ST EXP:35 | ST D/R:80 | Brk:75                  S1 | S2 | throttle brake weight
════════════════════════════════════════════
12  17.069          │ BEST              L9
11  17.412          │          16.902
10  16.902          │ AVG          12 laps      latest laps | best + average
 9  17.230          │          17.311
```

Controls: **ENTER** mutes or unmutes the voice ("M" shows in the top bar when muted).
**Hold ENTER** clears the run. A new run also starts by itself after a stop longer than `max_lap`.

Each lap time is spoken (e.g. "seventeen point four two"). A new best gets a high double beep,
a slower lap a low beep. Every lap is appended to `/LOGS/ezlap.csv` as date, model, lap, ms.

Settings at the top of the Lua file:

| Setting | Meaning |
|---|---|
| `SPEAK_LAPS` | voice on when the script starts |
| `SRC_EXP`, `SRC_DR` | knobs shown as ST EXP / ST D/R (default `s1`, `s2`) |
| `TH_INPUT`, `BRK_LINE` | where the brake weight is read from (input number; line, or 0 = the active line with a switch) |
| `CLOCK` | `"clock"` = time of day, `"timer1"` = model Timer 1 |

EdgeTX scripts can't read an input line's *Side* (x<0) setting, so `BRK_LINE` tells the script
which line is the brake line. `Brk:GV` means the weight is set by a global variable.

## 5b. With the EdgeTX MT12 Surface firmware (no Lua script)

[EdgeTX MT12 Surface](https://github.com/tegots123/EdgeTX-MT12-Surface) is an EdgeTX fork for the MT12 made for RC cars.
It reads the trackside's text in the firmware, so `ezlap.lua` isn't needed. Remove it from the SD card:
on the AUX1 header the script and the firmware would split the lines between them.

1. Flash EdgeTX MT12 Surface (its README lists the files and the steps).
2. On the radio, CAR SETUP › Race & runs › Laps › **Lap source**:

   | In this repository | Lap source |
   |---|---|
   | Option A or B: trackside ELRS receiver, FM sensor | **Telemetry** |
   | Option C: XIAO in the AUX socket (SYS › HARDWARE › AUX socket: Laps, the default), or on the internal AUX1 header (AUX1 = LUA) | **AUX port** |
   | Both, or not sure | **Auto**: the AUX port first; a lap that arrives both ways counts once |

3. The **Input** line under Lap source shows what came in last: `AUX L12 23.456`,
   `AUX: no trackside` (the radio-side XIAO sends `EZ NOLINK`), `AUX: bad signal` (something on the
   socket, but no EasyLap line), `AUX: nothing`, or `FM EZ WAIT`. A line from the socket counts
   when it arrives twice in a row (the XIAO sends each line 4 times a second), so a damaged line
   never makes a lap. The AUX socket needs EdgeTX MT12 Surface 4dde242 (17 Dec 2026) or later.

The laps show on the Drive and Laps pages with best, average and a lap target, are spoken, and are
logged to `/LOGS/ezlap.csv` with the chassis setup in use. With `EZ NOLINK` the Laps page says
NO TRACKSIDE (NO LINK during a run). The texts are the same ones the Lua script reads (`EZ WAIT`,
`L0 START`, `L12 23.456`), so nothing changes on the PC or on either XIAO.

## 6. Test in this order

1. **The link:** for A and B, run the sensor check in section 2. For C, type `INFO` in the radio-side
   XIAO's Serial Monitor: *packets received* should rise. With EdgeTX MT12 Surface, the **Input** line under
   Lap source shows `AUX EZ WAIT`.
2. **Fake laps:** `ezlap.exe -simulate -simlap 10`. The radio goes from `EZ WAIT` to laps and speaks
   them. Stuck on `EZ WAIT`? Check that ezlap.exe found the trackside (section 4).
3. **Real laps:** double-click `ezlap.exe` with the decoder plugged in and drive over the loop.
4. **Before driving for real:** check your car receiver's failsafe.

## 7. Notes

- **Delay:** the EasyLap sends passings about once a second, so a callout can come up to about a second
  after the line. The **times are exact**, because they come from the decoder's own clock.
- **Robitronic checksum:** not checked, because the algorithm isn't publicly documented. Frames are checked by
  length and type instead. If you ever get junk IDs, run the Python version with `--raw` and keep the bytes.
- **EasyLap not found:** ezlap.exe lists the USB devices it can see. Unplug the EasyLap and run it again:
  the line that disappears is the decoder. Put its ID in `decoder_usb_id`.
- **Rebuilding the exe:** the Go source is in `exe/`. Build it with
  `GOOS=windows GOARCH=amd64 go build -o ezlap.exe` (standard library only, no dependencies).
- **FM sensor missing:** check that telemetry ratio isn't Off, the TX wire goes to the receiver's **RX** pad,
  the receiver protocol is CRSF and the grounds are shared. With the Arduino Serial Monitor, send `INFO`
  to the ESP32: *frames sent* should rise, and *bytes from receiver* rises if the receiver's TX wire is connected.
  Send `LAP,0,5,12345,12345` to push a test lap to the radio by hand.
- **Car on ELRS too:** an ELRS link carries telemetry from only one receiver, so the car receiver and the
  trackside EP2 can't both send it. Use **Option C** (section 3b) to keep the car's telemetry, or tick
  *"Force telemetry OFF"* in the car receiver's WebUI and keep using the EP2.
- **Model Match:** give the lap-timer model a unique receiver number (MDL › SETUP › External RF ›
  Receiver No.) and turn Model Match on in the ELRS Lua, so the trackside receiver only connects to that model.
- **Several drivers:** each driver would need their own trackside receiver bound to their radio. ezlap.exe
  currently feeds one receiver (one transponder). Feeding several from one decoder is a small change.

## Credits

- Robitronic serial protocol description from the FlipSide Racing lap counter wiki.
- EasyLap = CP2110 + Robitronic protocol, as documented in
  [florin-rosca-us/easylap-server](https://github.com/florin-rosca-us/easylap-server).
- Futaba T-FHSS SR support in the [Multiprotocol module](https://github.com/pascallanger/DIY-Multiprotocol-TX-Module).
