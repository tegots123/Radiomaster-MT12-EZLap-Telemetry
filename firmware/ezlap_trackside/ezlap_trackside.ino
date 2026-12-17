// EasyLap -> MT12 bridge: TRACKSIDE ESP32
//
// Sits next to the laptop. Reads lap lines from easylap_bridge.py over USB:
//     LAP,<uid>,<lap>,<lap_ms>,<best_ms>
//     UID,<uid>          (choose which transponder to follow; 0 = any)
// and writes them as CRSF "flight mode" telemetry into a trackside ELRS
// receiver, which is bound to the MT12's EXTERNAL ELRS module.
// The MT12 sees it as the FM sensor; ezlap.lua turns it into a lap screen.
//
// FM text:  "EZ WAIT" (no laps yet) | "L0 START" (first crossing) | "L12 23.456"
//
// The same text is also broadcast over ESP-NOW (WiFi channel 1) for the
// radio-side ESP32 on the MT12's AUX port (firmware/ezlap_radio). With that
// setup the EP2 is not needed: leave D6/D7 unconnected.
//
// Wiring, Seeed XIAO ESP32-C6 + HappyModel EP2:
//   XIAO D6 (TX)  -> EP2 RX pad
//   XIAO D7 (RX)  <- EP2 TX pad (optional, not used)
//   XIAO 5V       -> EP2 5V
//   XIAO GND      -> EP2 GND
// Other boards (e.g. ESP32-C3 SuperMini): TX = GPIO4, RX = GPIO3, see below.
// Arduino IDE: esp32 by Espressif, core 3.x; board "XIAO_ESP32C6";
// enable "USB CDC On Boot".

#include <Arduino.h>
#include <WiFi.h>
#include <esp_now.h>
#include <esp_wifi.h>

// ---------------- user settings ----------------
static uint32_t myTransponder = 0;            // 0 = any; the PC can change it with UID,<n>
#if defined(CONFIG_IDF_TARGET_ESP32C6)
// ESP32-C6 (Seeed XIAO ESP32-C6): header pins D6 = GPIO16 (TX), D7 = GPIO17 (RX).
// Don't use GPIO3 on the XIAO ESP32-C6: it powers the antenna switch.
static const int CRSF_TX_PIN = 16;
static const int CRSF_RX_PIN = 17;
#elif defined(D6) && defined(D7)
static const int CRSF_TX_PIN = D6;  // other XIAO boards
static const int CRSF_RX_PIN = D7;
#else
static const int CRSF_TX_PIN = 4;   // other boards, e.g. ESP32-C3 SuperMini
static const int CRSF_RX_PIN = 3;
#endif
static const uint32_t CRSF_BAUD = 420000;     // ELRS default
static const uint32_t SEND_PERIOD_MS = 200;
// -----------------------------------------------

// ESP-NOW broadcast to the radio-side ESP32 (must match ezlap_radio.ino)
#define EZ_MAGIC   0x324C5A45UL   // "EZL2"
#define EZ_CHANNEL 1
typedef struct __attribute__((packed)) {
  uint32_t magic;
  uint16_t seq;
  char text[18];
} EzPacket;
static const uint8_t BROADCAST[6] = {0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF};
static bool espnowOk = false;
static uint16_t espSeq = 0;
static uint32_t espSent = 0;

HardwareSerial Crsf(1);

static bool haveLap = false;
static uint16_t curLap = 0;
static uint32_t curLapMs = 0;
static bool changed = false;
static uint32_t lastSend = 0;
static uint32_t framesSent = 0;
static uint32_t bytesFromRx = 0;
static char line[96];
static size_t lineLen = 0;

// CRC8, polynomial 0xD5 (DVB-S2), as used by CRSF
static uint8_t crc8_d5(const uint8_t *data, size_t len) {
  uint8_t crc = 0;
  while (len--) {
    crc ^= *data++;
    for (int i = 0; i < 8; i++)
      crc = (crc & 0x80) ? (uint8_t)((crc << 1) ^ 0xD5) : (uint8_t)(crc << 1);
  }
  return crc;
}

static void sendFlightMode(const char *text) {
  uint8_t frame[24];
  size_t n = strlen(text);
  if (n > 15) n = 15;
  frame[0] = 0xC8;                      // flight-controller address
  frame[1] = (uint8_t)(n + 3);          // type + text + NUL + crc
  frame[2] = 0x21;                      // CRSF_FRAMETYPE_FLIGHT_MODE
  memcpy(&frame[3], text, n);
  frame[3 + n] = 0;
  frame[4 + n] = crc8_d5(&frame[2], n + 2);
  Crsf.write(frame, n + 5);
  framesSent++;
}

static void espnowSetup() {
#if defined(CONFIG_IDF_TARGET_ESP32C6)
  // Seeed XIAO ESP32-C6: GPIO3 LOW powers the RF switch, GPIO14 LOW selects the built-in antenna
  pinMode(3, OUTPUT);
  digitalWrite(3, LOW);
  pinMode(14, OUTPUT);
  digitalWrite(14, LOW);
#endif
  WiFi.mode(WIFI_STA);
  WiFi.disconnect();
  esp_wifi_set_channel(EZ_CHANNEL, WIFI_SECOND_CHAN_NONE);
  if (esp_now_init() != ESP_OK) {
    Serial.println("ESP-NOW init failed");
    return;
  }
  esp_now_peer_info_t peer = {};
  memcpy(peer.peer_addr, BROADCAST, 6);
  peer.channel = 0;
  peer.ifidx = WIFI_IF_STA;
  peer.encrypt = false;
  esp_now_add_peer(&peer);
  espnowOk = true;
}

static void espnowSend(const char *text) {
  if (!espnowOk) return;
  EzPacket p;
  p.magic = EZ_MAGIC;
  p.seq = espSeq;
  memset(p.text, 0, sizeof(p.text));
  strncpy(p.text, text, sizeof(p.text) - 1);
  esp_now_send(BROADCAST, (const uint8_t *)&p, sizeof(p));
  espSent++;
}

static void handleLine(char *s) {
  unsigned long uid, lap, lapMs, bestMs;
  if (sscanf(s, "LAP,%lu,%lu,%lu,%lu", &uid, &lap, &lapMs, &bestMs) == 4) {
    if (myTransponder != 0 && uid != myTransponder) return;
    curLap = (uint16_t)lap;
    curLapMs = lapMs;
    haveLap = true;
    changed = true;
    espSeq++;
    Serial.printf("lap uid=%lu lap=%lu ms=%lu\n", uid, lap, lapMs);
  } else if (sscanf(s, "UID,%lu", &uid) == 1) {
    myTransponder = uid;
    haveLap = false;
    changed = true;
    Serial.printf("following transponder %lu\n", uid);
  } else if (strncmp(s, "PING", 4) == 0) {
    Serial.println("PONG");
  } else if (strncmp(s, "INFO", 4) == 0) {
    Serial.printf("CRSF TX on GPIO%d, RX on GPIO%d, %lu baud, frames sent: %lu, bytes from receiver: %lu\n",
                  CRSF_TX_PIN, CRSF_RX_PIN, (unsigned long)CRSF_BAUD,
                  (unsigned long)framesSent, (unsigned long)bytesFromRx);
    Serial.printf("ESP-NOW %s, channel %d, packets sent: %lu\n", espnowOk ? "on" : "FAILED",
                  EZ_CHANNEL, (unsigned long)espSent);
  }
}

void setup() {
  Serial.begin(115200);
  Crsf.begin(CRSF_BAUD, SERIAL_8N1, CRSF_RX_PIN, CRSF_TX_PIN);
  espnowSetup();
  delay(200);
  Serial.printf("EZLAP trackside ready (CRSF TX on GPIO%d)\n", CRSF_TX_PIN);
}

void loop() {
  while (Serial.available()) {
    char c = (char)Serial.read();
    if (c == '\r') continue;
    if (c == '\n') {
      line[lineLen] = 0;
      handleLine(line);
      lineLen = 0;
    } else if (lineLen < sizeof(line) - 1) {
      line[lineLen++] = c;
    }
  }

  uint32_t now = millis();
  if (changed || now - lastSend >= SEND_PERIOD_MS) {
    char text[20];
    if (!haveLap)          strcpy(text, "EZ WAIT");
    else if (curLap == 0)  strcpy(text, "L0 START");
    else snprintf(text, sizeof(text), "L%u %lu.%03lu", curLap,
                  (unsigned long)(curLapMs / 1000), (unsigned long)(curLapMs % 1000));
    sendFlightMode(text);   // to the EP2 (if connected)
    espnowSend(text);       // to the radio-side ESP32 (if used)
    changed = false;
    lastSend = now;
  }

  while (Crsf.available()) { Crsf.read(); bytesFromRx++; }   // RC channels from the receiver (ignored)
  delay(2);
}
