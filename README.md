# weather

METAR, TAF and station service for Starfire Aviation's sites and LED METAR maps.

It keeps the latest weather for every reporting station in memory, refreshed from the
[aviationweather.gov](https://aviationweather.gov/data/api/) cache files, and serves it as
JSON with flight categories and the flags a map needs (lightning, freezing, snow, fog). It
has no web UI.

- **Public URL:** `https://api.starfireaviation.com/weather`
- **API description:** [`internal/api/openapi.yaml`](internal/api/openapi.yaml), also served at [`/openapi.yaml`](https://api.starfireaviation.com/weather/openapi.yaml)
- **Using the API:** [`docs/api.md`](docs/api.md) (examples, caching, limits, errors)
- **Plan and decisions:** [`docs/game-plan.md`](docs/game-plan.md)
- **Deploying:** [`docs/deploy.md`](docs/deploy.md) (manifests in [`deploy/k8s`](deploy/k8s))

## Endpoints

Identifiers can be ICAO (`KLZU`) or FAA (`LZU`), in any case. List endpoints need one of
`ids=`, `bbox=minLat,minLon,maxLat,maxLon`, `state=` (a US state unless `country=` is given)
or `country=`. `fields=a,b` trims each entry to those fields.

| Endpoint | What it returns | Cached for |
|---|---|---|
| `GET /v1/categories?ids=KLZU,KATL[&at=+3h]` | Per station, in the order asked: flight category, wind, gust, flags, age/stale. With `at=` in the future, from the TAF (worst category including TEMPO/PROB), falling back to the METAR | 60 s |
| `GET /v1/maps/{id}[?format=text][&at=+3h]` | Every LED of a map profile, in LED order: category, flags, windy, stale. `format=text` is one line per LED (`0 KLZU MVFR LH`) for ESP32s; see [`docs/maps.md`](docs/maps.md) | 60 s |
| `GET /v1/maps` | Map profiles: id, name, LED count, wind threshold | 1 h |
| `GET /v1/metars?ids=…` · `/v1/metars/{id}` | Latest METARs, decoded, with `category`, `ceilingFt`, `flags`, `ageMinutes`, `stale` | 60 s |
| `GET /v1/tafs?ids=…` · `/v1/tafs/{id}` | Current TAFs with each forecast group decoded | 5 min |
| `GET /v1/stations?…` · `/v1/stations/{id}` | Stations: name, state, country, position, what they report | 1 h |
| `GET /v1/metars/{id}/history` | Reserved; answers `501` until history storage is added | — |
| `GET /v1/status` | Version, and per data set: count, last check, last change, last error | — |
| `GET /healthz` · `/readyz` · `/metrics` | Liveness; readiness (once METARs have loaded); Prometheus metrics | — |

Every JSON response has an `ETag`. Send it back in `If-None-Match` to get an empty `304`
until the weather changes, which matters for map controllers on slow Wi-Fi.

```console
$ curl -s 'https://api.starfireaviation.com/weather/v1/categories?ids=KLZU,KATL'
{"count":2,"stations":[{"station":"KLZU","source":"metar","category":"LIFR","time":"2026-12-04T19:28:00Z","ageMinutes":12,"windSpeedKt":5,"flags":{"thunderstorm":false,"lightning":true,"freezing":false,"snow":false,"fog":false}}, ...]}
```

### Flight category

Worked out here from ceiling (lowest BKN/OVC/OVX layer, or vertical visibility) and
visibility, so METARs and TAF forecasts use the same rules:

| Category | Ceiling | | Visibility |
|---|---|---|---|
| LIFR | below 500 ft | or | below 1 SM |
| IFR | 500 to below 1,000 ft | or | 1 to below 3 SM |
| MVFR | 1,000 to 3,000 ft | or | 3 to 5 SM |
| VFR | above 3,000 ft or none | and | above 5 SM |

It matches aviationweather.gov's own category on every METAR where that site gives one
(checked across all 5,180 METARs of 2026-12-04 19:30Z). Where visibility is missing,
aviationweather.gov gives none; this service uses the ceiling alone, and an empty category
means neither is known.

## Running locally

Needs Go 1.27.

```console
$ make run        # http://localhost:8080, live data
$ make test       # no network needed
$ make lint       # vet, staticcheck, govulncheck
```

## Configuration

All settings are environment variables; none are secret.

| Variable | Default | |
|---|---|---|
| `ADDR` | `:8080` | Listen address |
| `UPSTREAM_URL` | `https://aviationweather.gov` | Where the cache files come from |
| `USER_AGENT` | `starfire-weather/<version> (+https://github.com/starfireaviation/weather)` | Sent upstream, as aviationweather.gov asks |
| `UPSTREAM_TIMEOUT` | `30s` | One download |
| `METAR_INTERVAL` | `1m` | The METAR file is rebuilt every minute (minimum 30s) |
| `TAF_INTERVAL` | `5m` | |
| `STATION_INTERVAL` | `24h` | |
| `STALE_AFTER` | `90m` | Age at which a METAR is flagged `stale` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_FORMAT` | `json` | `json` or `text` |
| `MAPS_DIR` | none | Directory of extra map profiles (`*.json`); one with a built-in id replaces it |

When upstream fails, the service keeps serving what it has (each METAR's `ageMinutes` and
`stale` show it ageing) and retries sooner than its usual interval.

## Layout

| Path | |
|---|---|
| `cmd/weather` | Entry point |
| `internal/awc` | Downloads (with ETag/If-Modified-Since) and parses the METAR CSV, TAF XML and station JSON |
| `internal/wx` | Types, flight category, ceiling, flags, TAF conditions at a given time |
| `internal/store` | In-memory store, plus the `Recorder` and `History` interfaces history storage will implement |
| `internal/maps` | Map profiles; built-in ones in `internal/maps/profiles` |
| `internal/poller` | Fetches each data set on its interval |
| `internal/api` | HTTP handlers and the OpenAPI description |
| `deploy/k8s` | Kustomize manifests for the k3s cluster |

## Releases

Commits follow [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`,
`docs:` …). release-please keeps a release PR open; merging it tags `vX.Y.Z` and publishes
`ghcr.io/starfireaviation/weather:X.Y.Z` for arm64 and amd64.

## License

Apache 2.0. Copyright Starfire Aviation, LLC.
