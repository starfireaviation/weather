# Using the weather API

A guide to calling the service, with examples. The full description of every endpoint and
field is the OpenAPI spec:

- **Live:** <https://api.starfireaviation.com/weather/openapi.yaml> (always matches the
  running release)
- **In the repo:** [`internal/api/openapi.yaml`](../internal/api/openapi.yaml)

Both are OpenAPI 3.1, so they load straight into Swagger UI, Postman, Insomnia or a client
generator. The endpoint table and flight category rules are in the [README](../README.md);
map profiles, the text format's flag letters and ESP32 firmware are in [`maps.md`](maps.md).

## Basics

- **Base URL:** `https://api.starfireaviation.com/weather`
- **Auth:** none. Every endpoint is a public, read only `GET`.
- **Identifiers:** ICAO or FAA, in any case. `KLZU`, `LZU` and `lzu` are the same station.
- **Picking stations:** list endpoints need one of these:
  - `ids=KLZU,KATL` (at most 1000)
  - `bbox=minLat,minLon,maxLat,maxLon`
  - `state=GA` (a US state unless `country=` is given)
  - `country=US`
- **Trimming:** `fields=category,flags` returns only those top level fields. `station` is
  always included.
- **Order:** `ids=` results come back in the order asked. Ids with no data are listed in
  `missing` (or, on `/v1/categories`, kept in place with `source: "none"`).
- **Forecasts:** `/v1/categories` and `/v1/maps/{id}` take `at=`: `now` (the default),
  `+3h`, `+90m` or an RFC 3339 time, at most 36 hours ahead. A future time uses the TAF and
  falls back to the METAR for stations with no TAF. Write `+` as `%2B` in a URL.

## Endpoints

| Endpoint | Returns | `max-age` |
|---|---|---|
| `/v1/metars?…` · `/v1/metars/{id}` | Latest METARs, decoded, with `category`, `flags`, `ageMinutes`, `stale` | 60 s |
| `/v1/tafs?…` · `/v1/tafs/{id}` | Current TAFs, each forecast group decoded with its own category | 5 min |
| `/v1/stations?…` · `/v1/stations/{id}` | Names, ICAO/IATA/FAA codes, position, elevation, what each station reports | 1 h |
| `/v1/categories?…[&at=]` | Flight category, wind and flags per station, for maps and dashboards | 60 s |
| `/v1/maps` | Map profiles the service knows | 1 h |
| `/v1/maps/{id}[?format=text][&at=]` | Every LED of one map, in LED order | 60 s |
| `/v1/status` | Version, stale limit, and each data set's count, last check and last change | 0 |
| `/v1/metars/{id}/history` | Always `501` until history storage is added | |
| `/healthz` | `ok` | no-store |
| `/openapi.yaml` | The spec | 1 h |

`/readyz` and `/metrics` are in the spec but stay inside the cluster. From outside they
answer `404`.

## Examples

### One METAR

```console
$ curl -s https://api.starfireaviation.com/weather/v1/metars/KLZU | jq '{station, raw, category, ageMinutes}'
{
  "station": "KLZU",
  "raw": "METAR KLZU 100156Z AUTO 00000KT 5SM HZ FEW050 OVC090 09/ A3007 RMK AO2 RAE22 SLP196 P0000 T0094 $",
  "category": "MVFR",
  "ageMinutes": 10
}
```

### Several stations, only the fields you need

```console
$ curl -s 'https://api.starfireaviation.com/weather/v1/metars?ids=KLZU,KPDK,KZZZ&fields=category,windSpeedKt'
{"count":2,"metars":[{"category":"MVFR","station":"KLZU","windSpeedKt":0},{"category":"MVFR","station":"KPDK","windSpeedKt":0}],"missing":["KZZZ"]}
```

### A TAF

```console
$ curl -s https://api.starfireaviation.com/weather/v1/tafs/KATL | jq -c '{issued, validTo, first: .forecasts[0]}'
{"issued":"2026-12-10T01:52:00Z","validTo":"2026-12-11T06:00:00Z","first":{"from":"2026-12-10T02:00:00Z","to":"2026-12-10T04:00:00Z","windVariable":true,"windSpeedKt":3,"visibilitySm":6,"weather":"BR VCSH","clouds":[{"cover":"BKN","baseFtAgl":800},{"cover":"BKN","baseFtAgl":1500}],"category":"IFR"}}
```

### Every station in a state

```console
$ curl -s 'https://api.starfireaviation.com/weather/v1/categories?state=GA' | jq '.count'
79
```

### Three hours from now

```console
$ curl -s 'https://api.starfireaviation.com/weather/v1/categories?ids=KLZU,KATL&at=%2B3h' | jq -c '.stations[] | {station, source, category, worstCategory}'
{"station":"KLZU","source":"metar","category":"MVFR","worstCategory":null}
{"station":"KATL","source":"taf","category":"IFR","worstCategory":"IFR"}
```

KLZU has no TAF, so its answer is the current METAR.

### A map, as text

```console
$ curl -s 'https://api.starfireaviation.com/weather/v1/maps/klzu-gift?format=text' | head -4
0 KLZU MVFR H
1 K18A MVFR -
2 K3J7 - N
3 K49A VFR -
```

One line per LED: `<index> <station> <category> <flags>`, with `-` for an empty field. The
flag letters are in [`maps.md`](maps.md#text-format).

### Station details

```console
$ curl -s https://api.starfireaviation.com/weather/v1/stations/LZU
{"icao":"KLZU","iata":"LZU","faa":"LZU","name":"Lawrenceville/Gwinnett Cnty","state":"GA","country":"US","lat":33.9828,"lon":-83.95851,"elevationM":316,"reports":["METAR"]}
```

## Caching and polling

Every response carries `Cache-Control` and an `ETag`. Cloudflare caches `/v1/` responses for
the `max-age` above, so repeat requests are answered at the edge (`cf-cache-status: HIT`)
without reaching the cluster.

A client that polls should send the last `ETag` back in `If-None-Match`. Until the data
changes the answer is an empty `304`, which is what a map controller on slow Wi-Fi wants:

```console
$ E=$(curl -sI 'https://api.starfireaviation.com/weather/v1/maps/klzu-gift?format=text' | awk -F': ' 'tolower($1)=="etag"{print $2}' | tr -d '\r')
$ curl -s -o /dev/null -w '%{http_code}\n' -H "If-None-Match: $E" 'https://api.starfireaviation.com/weather/v1/maps/klzu-gift?format=text'
304
```

Polling more often than `max-age` gains nothing. Once a minute is plenty for METARs and maps.

## Limits

Each IP gets **50 requests per 10 seconds**; past that, Cloudflare blocks it for 10
seconds. A map polling once a minute is far below that, even with every panel in the hangar
behind one address.

## Errors

Errors are JSON with a single `error` field:

| Status | Example |
|---|---|
| `400` | `/v1/metars` with no stations: `{"error":"give ids=, bbox=, state= or country="}` |
| `400` | `at=+48h`: `{"error":"at can be at most 36h0m0s ahead"}` |
| `404` | `/v1/metars/XXXX`: `{"error":"no recent METAR for XXXX"}` |
| `501` | `/v1/metars/KLZU/history`: `{"error":"history is not enabled on this service yet"}` |

An old METAR is not an error. It comes back with `ageMinutes` climbing and `stale: true`
after 90 minutes, and `/v1/status` shows each data set's last check, last change and last
error.

## Good to know

- Duplicate ids are not merged: `ids=KLZU,LZU` returns KLZU twice and counts it twice.
- An empty `category` means there wasn't enough in the report to decide.
- `/v1/status` has no schema in the spec yet. Its shape today:

  ```json
  {"version":"v0.2.0","staleAfter":"1h30m0s","history":false,
   "datasets":{"metars":{"count":5018,"checked":"…","updated":"…"},
               "stations":{"count":8934,"checked":"…","updated":"…"},
               "tafs":{"count":2940,"checked":"…","updated":"…"}}}
  ```
