# Weather service: game plan

December 2026. Go rewrite of the 2022 Java service
([briansmichael/weather](https://github.com/briansmichael/weather)), deployed on the k3s
Raspberry Pi cluster in the hangar and reachable from the internet like ttug.net.

## Who uses it

| Client | Needs |
|---|---|
| KLZU gift map (ESP32, 47 stations, due 2026-12-25) | Category and flags per LED, small responses, ETag; must keep working when the cluster is down (falls back to aviationweather.gov directly) |
| Hangar LED METAR map (10 panels, about 460–530 Class B/C/D stations) | The same, per panel; TAF forecast mode (+1 to 6 h) |
| Aircraft sites (N42BM, N5448P, N3420E), areasontofly.com | Current weather now; weather at the time of a log entry or trip later (history) |
| WOPR, Slack | Later: "category changed" events |

## Decisions

| Topic | Decision |
|---|---|
| Language | Go, standard library only |
| Upstream | aviationweather.gov cache files (`metars.cache.csv.gz`, `tafs.cache.xml.gz`, `stations.cache.json.gz`): all stations in one request each, as aviationweather.gov asks bulk users to do; conditional requests (ETag) so unchanged files cost a 304 |
| Storage | In memory. No history for now, but every new METAR and TAF goes through a `Recorder` (a no-op today) and the API reserves `/v1/metars/{id}/history` (501 today), so a CloudNativePG history can be added without changing clients |
| URL | `https://api.starfireaviation.com/weather`, a path on the shared API hostname; Traefik strips `/weather` |
| Visibility | Public repo, public image. No Cloudflare Access app: the data is public and ESP32 maps can't sign in. Cloudflare caches responses and a rate-limit rule protects the Pis |
| Flight category | Computed here for METARs and TAFs alike; matches aviationweather.gov's on every METAR where it gives one |
| Delivery | Same as ttug.net: GitHub Actions, release-please SemVer tags, multi-arch image on GHCR, kustomize manifests in `deploy/k8s` |
| Domain | starfireaviation.com moves its DNS from Squarespace to Cloudflare (registration stays at Squarespace); Proton keeps the mail (MX, SPF, DKIM, DMARC copied exactly, DNS only; no Cloudflare Email Routing on this domain) |

## Phases

| # | Phase | Done when | Status |
|---|---|---|---|
| 0 | Repo, access, decisions | Repo exists and Claude can push | Done 2026-12-04 |
| 1 | Core service: fetch, parse, store, `/v1` API, tests from real upstream files | `go test ./...` passes; a local run serves KLZU | Done 2026-12-04 |
| 2 | Image and CI: Dockerfile, multi-arch build, release-please, Renovate | `v0.1.0` publishes `ghcr.io/starfireaviation/weather` | Done 2026-12-04: v0.1.0 published (public) |
| 3 | Deploy: `deploy/k8s` (namespace, Deployment, Service, Ingress with StripPrefix, PDB), `api.starfireaviation.com` tunnel hostname, Cloudflare cache and rate-limit rules, `docs/deploy.md` | `curl https://api.starfireaviation.com/weather/v1/metars/KLZU` works from a phone on cellular; deleting a pod drops no requests | Manifests and [runbook](deploy.md) written; applying waits on the starfireaviation.com move to Cloudflare |
| 4 | Map features: map profiles (stations in LED order, e.g. `klzu-gift`), a compact `/v1/maps/{id}` response, wind/gust thresholds | The KLZU gift map's ESP32 runs off the service, falling back to aviationweather.gov | Service side done (`/v1/maps`, `klzu-gift`); LED order and firmware to confirm |
| 5 | Operations: outside uptime check on `/healthz`, alert when data goes stale, vault copy of the runbook | Monitor green | |
| 6 | Later: history in CloudNativePG, NATS events, PIREPs/AIRMETs, MOS | As the aircraft sites and WOPR need them | |

## Risks

| Risk | Mitigation |
|---|---|
| The KLZU gift map is at a friend's house | The firmware falls back to aviationweather.gov when the service can't be reached |
| ESP32 TLS | Cloudflare's edge certificates can come from more than one CA; use the ESP-IDF certificate bundle, don't pin one root |
| Upstream format changes or outages | Columns are read by name; tests use real files; the service keeps serving the last data, flagged stale, and retries sooner |
| Single home site (Starlink, power) | Cloudflare edge caching softens short outages; the maps fall back to aviationweather.gov |
| Upstream etiquette | One request per file per interval per replica, conditional, with an identifying User-Agent |

## What was learned from the Java service

- Kept: the `fields=` filter, a health endpoint.
- Dropped: the Atlanta-sectional-only station check, the TLS-disabling trust manager, Helm,
  the retired `cgi-bin/json/MetarJSON.php` endpoint, and the database-backed key/value cache.
