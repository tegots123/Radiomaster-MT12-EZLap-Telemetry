-- ezlap.lua : EasyLap lap times on the RadioMaster MT12 (EdgeTX telemetry script)
--
-- Screen (128 x 64):
--   +--------------------------------------------+  black bar, white text
--   | MODEL NAME        12 LAPS            17:24 |
--   +--------------------------------------------+
--   ST EXP:35 | ST D/R:80 | Brk:75
--   ============================================  black separator
--   12  17.069         |  BEST  L9
--   11  17.412         |   16.902
--   10  16.902 (best)  |  AVG  12 laps
--    9  ...            |   17.311
--
-- Lap text comes from the radio-side ESP32 on the AUX port (SYS > Hardware >
-- Serial port: AUX1 = LUA) or, when nothing arrives there, from the "FM"
-- telemetry sensor sent by a trackside ELRS receiver:
--   "EZ WAIT" (no laps yet) | "L0 START" (new run) | "L12 23.456" (lap 12 = 23.456 s)
-- Every lap is spoken, a new best gets a high beep, a slower lap a low beep,
-- and laps are logged to /LOGS/ezlap.csv.
-- Press ENTER to mute / unmute the voice and beeps ("M" in the top bar = muted).
-- Hold ENTER to clear the run.
--
-- Install: /SCRIPTS/TELEMETRY/ezlap.lua on the SD card, then
-- Model > Display > Screen 1 = Script "ezlap". Press TELE on the main screen.

---------------------------------------------------------------- settings
local SENSOR      = "FM"
local SPEAK_LAPS  = true                -- voice on when the script starts
local BEEP_BEST   = true
local LOG_FILE    = "/LOGS/ezlap.csv"   -- nil to disable
local KEEP_LAPS   = 20                  -- laps kept for the list on the left

local SRC_EXP     = "s1"                -- shown as ST EXP
local SRC_DR      = "s2"                -- shown as ST D/R
-- Brk = weight of the throttle input's brake line (the one with Side "x<0")
local TH_INPUT    = 2                   -- throttle input number as shown in INPUTS (I2 = 2)
local BRK_LINE    = 0                   -- that input's brake line, counted from 1 (top line = 1)
                                        -- 0 = auto: the active line that has a switch
                                        --     (e.g. brake rates selected with SA)

local CLOCK       = "clock"             -- "clock" = time of day, "timer1" = model Timer 1
---------------------------------------------------------------- state
local lastText = nil
local laps = {}                 -- newest first: { n = lap, ms = time }
local best, bestLap = nil, 0
local lapCount, sumMs = 0, 0    -- for the lap counter and the average
local modelName = ""
local soundOn = SPEAK_LAPS        -- toggled with ENTER

local function fmt(ms)
  if not ms then return "--.---" end
  return string.format("%d.%03d", math.floor(ms / 1000), ms % 1000)
end

local function pct(v)           -- -1024..1024 -> -100..100
  if type(v) ~= "number" then return 0 end
  local p = v * 100 / 1024
  if p >= 0 then return math.floor(p + 0.5) end
  return -math.floor(-p + 0.5)
end

local brkCache, brkTime = "--", -100
local function brakeWeight()
  local now = getTime()                       -- 10 ms ticks
  if now - brkTime < 50 then return brkCache end
  brkTime = now
  local input = TH_INPUT - 1
  local count = model.getInputsCount(input) or 0
  local line = nil
  if BRK_LINE > 0 then
    if BRK_LINE <= count then line = model.getInput(input, BRK_LINE - 1) end
  else
    for i = 0, count - 1 do
      local l = model.getInput(input, i)
      if l and l.switch and l.switch ~= 0 and getSwitchValue(l.switch) then
        line = l
        break
      end
    end
  end
  if not line or type(line.weight) ~= "number" then
    brkCache = "--"
  elseif line.weight > 500 or line.weight < -500 then
    brkCache = "GV"                           -- weight set by a global variable
  else
    brkCache = tostring(line.weight)
  end
  return brkCache
end

local function clockText()
  if CLOCK == "timer1" and model.getTimer then
    local t = model.getTimer(0)
    local s = (t and t.value) or 0
    if s < 0 then s = -s end
    return string.format("%02d:%02d", math.floor(s / 60), s % 60)
  end
  local dt = getDateTime()
  return string.format("%02d:%02d", dt.hour, dt.min)
end

---------------------------------------------------------------- laps
local function clearRun()
  laps = {}
  best, bestLap = nil, 0
  lapCount, sumMs = 0, 0
end

local function logLap(n, ms)
  if not LOG_FILE then return end
  local f = io.open(LOG_FILE, "a")
  if not f then return end
  local dt = getDateTime()
  io.write(f, string.format("%04d-%02d-%02d %02d:%02d:%02d,%s,%d,%d\n",
    dt.year, dt.mon, dt.day, dt.hour, dt.min, dt.sec, modelName, n, ms))
  io.close(f)
end

local function newLap(n, ms)
  local prevBest = best
  -- newest first; shift by hand (no 'table' library on this radio)
  local count = #laps
  if count >= KEEP_LAPS then
    laps[KEEP_LAPS] = nil
    count = KEEP_LAPS - 1
  end
  for i = count, 1, -1 do
    laps[i + 1] = laps[i]
  end
  laps[1] = { n = n, ms = ms }

  lapCount = lapCount + 1
  sumMs = sumMs + ms
  if best == nil or ms < best then best, bestLap = ms, n end

  if soundOn then playNumber(math.floor(ms / 10), 0, PREC2) end
  if soundOn and BEEP_BEST and prevBest then
    if ms < prevBest then
      playTone(2000, 120, 40)
      playTone(2500, 120, 0)
    else
      playTone(600, 150, 0)
    end
  end
  logLap(n, ms)
end

local lastLapLine = nil   -- last lap/start line acted on (sources repeat their state)
local function handleText(text)
  if text == "EZ WAIT" then return end
  if text == lastLapLine then return end
  if string.sub(text, 1, 2) == "L0" then
    lastLapLine = text
    clearRun()
    if soundOn then playTone(1500, 80, 0) end
    return
  end
  local n, sec, frac = string.match(text, "^L(%d+) (%d+)%.(%d+)$")
  if n then
    lastLapLine = text
    newLap(tonumber(n), tonumber(sec) * 1000 + tonumber(frac))
  end
end

-- Lap text from the radio-side ESP32 on the AUX port (AUX1 = LUA):
-- lines like "EZ L12 23.456", "EZ EZ WAIT" or "EZ NOLINK"
local serBuf = ""
local serialTime = -10000
local function readSerial()
  if not serialRead then return nil end
  local s = serialRead()
  if s and #s > 0 then
    serBuf = serBuf .. s
    if #serBuf > 256 then serBuf = string.sub(serBuf, -128) end
  end
  local latest = nil
  while true do
    local nl = string.find(serBuf, "\n", 1, true)
    if not nl then break end
    local line = string.sub(serBuf, 1, nl - 1)
    serBuf = string.sub(serBuf, nl + 1)
    if string.sub(line, -1) == "\r" then line = string.sub(line, 1, -2) end
    if string.sub(line, 1, 3) == "EZ " then latest = string.sub(line, 4) end
  end
  return latest
end

local status = "NO DATA"
local source = ""
local function poll()
  local v = readSerial()
  if v then
    serialTime = getTime()
    source = "AUX"
  elseif getTime() - serialTime < 300 then
    return                    -- AUX is the active source (heard within 3 s)
  else
    v = getValue(SENSOR)      -- otherwise the FM sensor (trackside ELRS receiver)
    if type(v) ~= "string" then
      status = "NO DATA"
      return
    end
    source = "FM"
  end
  if v == "NOLINK" then
    status = "NO LINK"
    return
  end
  status = (v == "EZ WAIT") and "WAIT" or ""
  if lastText == nil then
    lastText = v              -- first read after loading: don't replay an old lap
    lastLapLine = v
    return
  end
  if v ~= lastText then
    lastText = v
    handleText(v)
  end
end

---------------------------------------------------------------- drawing
-- x position right after the last text drawn (falls back to an estimate)
local function after(fallback)
  if lcd.getLastRightPos then return lcd.getLastRightPos() end
  return fallback
end

local function drawTopBar()
  lcd.drawFilledRectangle(0, 0, LCD_W, 9)
  local name = modelName
  if #name > 10 then name = string.sub(name, 1, 10) end
  lcd.drawText(1, 1, name, SMLSIZE + INVERS)

  local mid
  if status == "NO LINK" or (status ~= "" and lapCount == 0) then
    mid = status
  else
    mid = lapCount .. (lapCount == 1 and " LAP" or " LAPS")
  end
  lcd.drawText(64 - #mid * 2, 1, mid, SMLSIZE + INVERS)

  lcd.drawText(LCD_W - 1, 1, clockText(), SMLSIZE + INVERS + RIGHT)
  if not soundOn then
    lcd.drawText(LCD_W - 28, 1, "M", SMLSIZE + INVERS)
  end
end

local function drawSettingsLine()
  -- worst case "ST EXP:-100|ST D/R:-100|Brk:100" just fits 128 px in SMLSIZE
  local y = 11
  lcd.drawText(0, y, "ST EXP:" .. pct(getValue(SRC_EXP)), SMLSIZE)
  local x = after(44)
  lcd.drawText(x + 1, y, "|", SMLSIZE)
  x = after(x + 5)
  lcd.drawText(x + 1, y, "ST D/R:" .. pct(getValue(SRC_DR)), SMLSIZE)
  x = after(x + 45)
  lcd.drawText(x + 1, y, "|", SMLSIZE)
  x = after(x + 5)
  lcd.drawText(x + 1, y, "Brk:" .. brakeWeight(), SMLSIZE)
end

local function drawLaps()
  -- black separator
  lcd.drawFilledRectangle(0, 18, LCD_W, 2)
  -- vertical divider
  lcd.drawLine(63, 21, 63, LCD_H - 1, SOLID, FORCE)

  -- left: latest laps, newest on top
  if #laps == 0 then
    local msg = "Waiting..."
    if status == "NO DATA" then msg = "No lap data" end
    if status == "NO LINK" then msg = "No trackside link" end
    lcd.drawText(2, 24, msg, SMLSIZE)
  end
  for i = 1, 6 do
    local l = laps[i]
    if not l then break end
    local y = 21 + (i - 1) * 7
    local flags = SMLSIZE
    if l.ms == best then flags = flags + INVERS end
    lcd.drawText(1, y, string.format("%2d", l.n), SMLSIZE)
    lcd.drawText(14, y, fmt(l.ms), flags)
  end

  -- right: best and average
  lcd.drawText(66, 21, "BEST", SMLSIZE)
  if best then lcd.drawText(LCD_W - 1, 21, "L" .. bestLap, SMLSIZE + RIGHT) end
  lcd.drawText(LCD_W - 1, 28, fmt(best), MIDSIZE + RIGHT)

  lcd.drawText(66, 43, "AVG", SMLSIZE)
  if lapCount > 0 then
    lcd.drawText(LCD_W - 1, 43, lapCount .. " laps", SMLSIZE + RIGHT)
  end
  local avg = nil
  if lapCount > 0 then avg = math.floor(sumMs / lapCount + 0.5) end
  lcd.drawText(LCD_W - 1, 50, fmt(avg), MIDSIZE + RIGHT)
end

---------------------------------------------------------------- script
local function init()
  local info = model.getInfo()
  modelName = (info and info.name) or ""
  if setSerialBaudrate then setSerialBaudrate(115200) end   -- AUX port, LUA mode
end

local function background()
  poll()
end

local function run(event)
  poll()
  if event == EVT_VIRTUAL_ENTER_LONG then
    clearRun()
    killEvents(event)
  elseif event == EVT_VIRTUAL_ENTER then
    soundOn = not soundOn
    if soundOn then playTone(1800, 60, 0) end   -- short beep = voice back on
  end
  lcd.clear()
  drawTopBar()
  drawSettingsLine()
  drawLaps()
  return 0
end

return { init = init, background = background, run = run }
