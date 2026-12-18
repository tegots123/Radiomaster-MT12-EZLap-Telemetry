// EasyLap -> MT12 bridge: RADIO-SIDE ESP32 (on the MT12's AUX port)
//
// Receives the lap text that the trackside ESP32 (ezlap_trackside.ino)
// broadcasts over ESP-NOW and writes it to the MT12's AUX serial port,
// where ezlap.lua reads it. Lap times never go through ELRS, so the car's
// receiver keeps all its own telemetry (battery voltage, link quality).
//
// Lines sent to the radio, 4 times a second:
//   "EZ EZ WAIT"     trackside alive, no laps yet
//   "EZ L0 START"    first crossing
//   "EZ L12 23.456"  lap 12 took 23.456 s
//   "EZ NOLINK"      nothing heard from the trackside for 3 s
//
// MT12 setup: with the EdgeTX MT12 Surface firmware, plug it into the AUX socket on the
// side of the radio (no setting). With stock EdgeTX and ezlap.lua, wire it to
// the internal AUX1 header and set SYS > Hardware > Serial port: AUX1 = LUA
// (the AUX socket on the side is a servo-test output stock EdgeTX can't read).
//
// Wiring, Seeed XIAO ESP32-C6 (TX = AUX_TX_PIN below, D6 by default):
//   AUX socket (EdgeTX MT12 Surface): XIAO TX -> S, XIAO 5V -> +, XIAO GND -> -
//   AUX1 header (inside the radio; CHECK ITS PINOUT WITH A MULTIMETER FIRST):
//     XIAO TX   -> AUX1 RX (the radio's input)
//     XIAO RX   <- AUX1 TX (optional, not used)
//     XIAO GND  -> AUX1 GND
//   Power: XIAO 5V/VBUS from a 5 V pin, or XIAO 3V3 from a 3.3 V pin - never both,
//          and never more than 5 V. Or power the XIAO from its own USB.
// Arduino IDE: esp32 by Espressif, core 3.x; board "XIAO_ESP32C6";
// enable "USB CDC On Boot".

#include <Arduino.h>
#include <WiFi.h>
#include <esp_now.h>
#include <esp_wifi.h>

// ---------------- settings ----------------
static const uint32_t AUX_BAUD = 115200;      // EdgeTX AUX port in LUA mode
static const uint32_t SEND_PERIOD_MS = 250;
static const uint32_t LINK_TIMEOUT_MS = 3000;
#if defined(CONFIG_IDF_TARGET_ESP32C6)
static const int AUX_TX_PIN = 16;             // XIAO ESP32-C6 D6
static const int AUX_RX_PIN = 17;             // XIAO ESP32-C6 D7
#elif defined(D6) && defined(D7)
static const int AUX_TX_PIN = D6;             // other XIAO boards
static const int AUX_RX_PIN = D7;
#else
static const int AUX_TX_PIN = 4;              // other boards, e.g. ESP32-C3 SuperMini
static const int AUX_RX_PIN = 3;
#endif
// ------------------------------------------

// must match ezlap_trackside.ino
#define EZ_MAGIC   0x324C5A45UL   // "EZL2"
#define EZ_CHANNEL 1
typedef struct __attribute__((packed)) {
  uint32_t magic;
  uint16_t seq;
  char text[18];
} EzPacket;

HardwareSerial Aux(1);

static portMUX_TYPE mux = portMUX_INITIALIZER_UNLOCKED;
static char curText[18] = "";
static volatile uint32_t lastPacketMs = 0;
static volatile bool havePacket = false;
static volatile bool changed = false;
static volatile uint32_t packets = 0;
static uint32_t lastSend = 0;
static uint32_t linesSent = 0;

static void handlePacket(const uint8_t *data, int len) {
  if (len != (int)sizeof(EzPacket)) return;
  EzPacket p;
  memcpy(&p, data, sizeof(p));
  if (p.magic != EZ_MAGIC) return;
  p.text[sizeof(p.text) - 1] = 0;
  portENTER_CRITICAL(&mux);
  if (strcmp(curText, p.text) != 0) {
    strcpy(curText, p.text);
    changed = true;
  }
  lastPacketMs = millis();
  havePacket = true;
  packets++;
  portEXIT_CRITICAL(&mux);
}

#if ESP_ARDUINO_VERSION_MAJOR >= 3
static void onRecv(const esp_now_recv_info_t *info, const uint8_t *data, int len) { handlePacket(data, len); }
#else
static void onRecv(const uint8_t *mac, const uint8_t *data, int len) { handlePacket(data, len); }
#endif

void setup() {
  Serial.begin(115200);
  Aux.begin(AUX_BAUD, SERIAL_8N1, AUX_RX_PIN, AUX_TX_PIN);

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
  } else {
    esp_now_register_recv_cb(onRecv);
  }
  delay(200);
  Serial.printf("EZLAP radio ready (AUX TX on GPIO%d, %lu baud)\n", AUX_TX_PIN, (unsigned long)AUX_BAUD);
}

void loop() {
  uint32_t now = millis();
  if (changed || now - lastSend >= SEND_PERIOD_MS) {
    char text[18];
    bool linkOk;
    portENTER_CRITICAL(&mux);
    strcpy(text, curText);
    linkOk = havePacket && (now - lastPacketMs < LINK_TIMEOUT_MS);
    changed = false;
    portEXIT_CRITICAL(&mux);

    if (linkOk) {
      Aux.printf("EZ %s\n", text);
    } else {
      Aux.print("EZ NOLINK\n");
    }
    linesSent++;
    lastSend = now;
  }

  // USB debug: type INFO in the Serial Monitor
  while (Serial.available()) {
    static char cmd[16];
    static size_t n = 0;
    char c = (char)Serial.read();
    if (c == '\n' || c == '\r') {
      cmd[n] = 0;
      if (strncmp(cmd, "INFO", 4) == 0) {
        Serial.printf("AUX TX on GPIO%d, packets received: %lu, lines sent: %lu, current: \"%s\"\n",
                      AUX_TX_PIN, (unsigned long)packets, (unsigned long)linesSent, curText);
      }
      n = 0;
    } else if (n < sizeof(cmd) - 1) {
      cmd[n++] = c;
    }
  }
  while (Aux.available()) Aux.read();   // anything the radio sends is ignored
  delay(5);
}
