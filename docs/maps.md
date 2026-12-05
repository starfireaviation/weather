# Map profiles and LED map firmware

A map profile is an LED METAR map's stations in LED order. A controller asks for its map by
name and gets one entry per LED, in that order, so it can walk the answer and its LED strip
together without keeping a station list of its own.

## Profiles

Built-in profiles are JSON files in [`internal/maps/profiles`](../internal/maps/profiles):

```json
{
  "id": "klzu-gift",
  "name": "KLZU gift map",
  "home": "KLZU",
  "windKt": 25,
  "stations": ["KLZU", "K18A", "", "KATL"]
}
```

| Field | |
|---|---|
| `id` | Used in the URL: lowercase letters, digits, dashes |
| `name`, `description` | Free text; `name` defaults to `id` |
| `home` | The map's home airport; its LED gets the `H` flag (light it differently if you like) |
| `windKt` | Wind or gust, in knots, at which a station is flagged windy (`W`). Default 25 |
| `stations` | One ICAO or FAA identifier per LED, in LED order. `""` is an LED with no station (a legend LED, a gap in the strip), kept so the indexes match the strip |

Profiles are checked at startup: a bad file stops the service with a message naming it.

**Changing a map without a release.** Set `MAPS_DIR` to a directory of profile files (in the
cluster, a ConfigMap mounted as a volume). A file there with a built-in profile's `id` replaces
it; others are added. Restart the pods to pick up changes.

### `klzu-gift`

The 47 METAR stations on the 22×22 KLZU gift map, in the order of the station table in the
build notes. **That is not known to be the wiring order.** Before the map ships, check it
against the strip (light LED 0, 1, 2… with a test sketch and note which airport each sits on)
and reorder `stations` to match. Six of the 47 (K3J7, KHMP, KIIY, KJZP, KOKZ, KRHP) report
only now and then; they show as `N` (no data) when they have no recent METAR.

## Endpoints

| | |
|---|---|
| `GET /v1/maps` | The profiles: id, name, home, windKt, LED count |
| `GET /v1/maps/{id}` | JSON, one entry per LED: `index`, `station`, `source` (metar, taf, none), `category`, `worstCategory` (forecasts), `windSpeedKt`, `windGustKt`, `flags`, `windy`, `home`, `stale`, `ageMinutes`, `placeholder` |
| `GET /v1/maps/{id}?format=text` | The same, one short line per LED (below). About 650 bytes for 47 LEDs, against 9.5 KB of JSON |
| `&at=+3h` | Forecast: each station's TAF at that time (at most 36 h ahead), falling back to its METAR |

Both formats carry an `ETag` and `Cache-Control: max-age=60`.

### Text format

```text
0 KLZU MVFR LH
1 K18A LIFR TL
2 K3J7 - N
3 K49A VFR L
```

Each line is `<index> <station> <category> <flags>`, separated by single spaces and ending in
`\n`. An empty field is `-`, so every line has exactly four fields. A placeholder LED is
`5 - - -`. The category is `VFR`, `MVFR`, `IFR`, `LIFR` or `-` (unknown). In a forecast it is
the worst category including TEMPO and PROB groups.

| Letter | Meaning |
|---|---|
| `T` | Thunderstorm (in a forecast, also a thunderstorm in a TEMPO/PROB group) |
| `L` | Lightning: a thunderstorm, or LTG anywhere in the report, remarks included |
| `W` | Windy: wind or gust ≥ the profile's `windKt` |
| `Z` | Freezing precipitation or fog |
| `S` | Snow |
| `F` | Fog |
| `X` | Stale: the METAR is older than 90 minutes |
| `N` | No data: no METAR (and, in a forecast, no TAF) |
| `H` | The map's home airport |

New letters may be added later; ignore letters you don't know. The body holds nothing
clock-based, so the `ETag` changes only when some LED's line changes.

## Firmware (ESP32)

1. **Poll every 60 seconds** with `If-None-Match` set to the last `ETag`. A `304` has no body:
   leave the LEDs as they are. Polling faster gets nothing new (the METAR file upstream is
   rebuilt once a minute) and Cloudflare rate-limits hard pollers.
2. **Parse line by line.** Split on spaces; the first field is the LED index. Don't assume
   the line count matches your strip: ignore indexes past the end of the strip, and leave LEDs
   with no line dark.
3. **TLS.** Use the ESP-IDF certificate bundle (`esp_crt_bundle_attach`, or
   `WiFiClientSecure::setCACertBundle` in Arduino). Don't pin one root CA: Cloudflare can
   serve its edge certificate from more than one CA and changes them without notice.
4. **Fall back** to aviationweather.gov when the service fails 3 polls in a row (no
   connection, timeout, 5xx):
   `https://aviationweather.gov/api/data/metar?ids=KLZU,K18A,…&format=json`, and read
   `icaoId` and `fltCat` from each entry. That answer is **not in your order** and leaves out
   stations with no METAR, so match entries by `icaoId` against a station list compiled
   into the firmware. Go back to the service on the next poll that succeeds. Poll
   aviationweather.gov no more than every 5 minutes, and send a User-Agent naming the map.
5. **Show staleness.** If neither source has answered for 30 minutes, dim the strip or blink
   the home LED, so a stale map isn't read as current weather.

```cpp
// Arduino-ESP32 sketch outline: poll, 304, parse.
#include <HTTPClient.h>
#include <WiFiClientSecure.h>

extern const uint8_t x509_crt_bundle_start[] asm("_binary_x509_crt_bundle_start");

String etag;

bool poll() {
  WiFiClientSecure tls;
  tls.setCACertBundle(x509_crt_bundle_start);
  HTTPClient http;
  http.begin(tls, "https://api.starfireaviation.com/weather/v1/maps/klzu-gift?format=text");
  http.setUserAgent("klzu-gift-map/1.0");
  const char *keep[] = {"ETag"};
  http.collectHeaders(keep, 1);
  if (etag.length()) http.addHeader("If-None-Match", etag);
  int code = http.GET();
  if (code == 304) { http.end(); return true; }
  if (code != 200) { http.end(); return false; }
  etag = http.header("ETag");
  String body = http.getString();
  http.end();
  int start = 0;
  while (start < (int)body.length()) {
    int end = body.indexOf('\n', start);
    if (end < 0) end = body.length();
    String line = body.substring(start, end);
    start = end + 1;
    int a = line.indexOf(' '), b = line.indexOf(' ', a + 1), c = line.indexOf(' ', b + 1);
    if (a < 0 || b < 0 || c < 0) continue;
    int led = line.substring(0, a).toInt();
    String category = line.substring(b + 1, c);   // VFR, MVFR, IFR, LIFR or -
    String flags = line.substring(c + 1);         // e.g. "TL" or "-"
    setLed(led, category, flags);                 // your colours and blink rules
  }
  return true;
}
```
