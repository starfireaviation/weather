# Deploying the weather service

The manifests are in [`deploy/k8s/`](../deploy/k8s), a kustomization that works with plain
`kubectl apply -k` today, or with Flux later (point a Flux `Kustomization` at the same folder).
Nothing secret is needed: the image is public and every setting is in `config.yaml`.

What gets created in namespace `weather`:

| Resource | What it is |
|---|---|
| `ConfigMap` `weather-config` | All settings (intervals, stale limit, logging) |
| `Deployment` `weather` + `PodDisruptionBudget` | 2 replicas spread across nodes, non-root, read-only root filesystem, all capabilities dropped; requests 20m CPU / 64Mi, limit 192Mi |
| `Service` `weather` | Port 80 to the pods' 8080 |
| `Middleware` `strip-prefix` + `Ingress` `weather` | `api.starfireaviation.com/weather/...` to the pods with `/weather` removed. Only `/weather`, `/weather/v1/...`, `/weather/healthz` and `/weather/openapi.yaml` are routed; `/metrics` and `/readyz` stay inside the cluster |

The namespace enforces the Kubernetes **restricted** pod security standard. There is no
database and no volume: the weather lives in memory and reloads from aviationweather.gov in a
second or two after a restart.

## 0. Before you start: starfireaviation.com on Cloudflare

`api.starfireaviation.com` has to be a hostname in a Cloudflare zone in the same account as the
`k3s` tunnel. starfireaviation.com is registered at Squarespace and its mail is at Proton, so
move only its DNS, and copy Proton's records first:

1. **Proton:** Settings → Domain names → starfireaviation.com: note every record it requires.
   That is usually the `protonmail-verification=…` TXT, MX `mail.protonmail.ch` (10) and
   `mailsec.protonmail.ch` (20), SPF `v=spf1 include:_spf.protonmail.ch ~all`, the three DKIM
   CNAMEs (`protonmail`, `protonmail2`, `protonmail3._domainkey`) and `_dmarc`.
2. **Squarespace:** Domains → starfireaviation.com → DNS: screenshot every record. Turn DNSSEC
   off if it is on.
3. **Cloudflare:** Add a domain → `starfireaviation.com` → Free. Check the imported records
   against Proton's list (the scan often misses the DKIM CNAMEs) and set every mail record to
   **DNS only**. Do **not** turn on Email Routing for this domain: it would replace Proton's MX.
4. **Squarespace:** Nameservers → custom → the two Cloudflare nameservers.
5. When Cloudflare shows the zone **Active**: Proton's domain page shows every check green, and
   mail from another account to brian@starfireaviation.com and back shows DKIM `pass`. Then turn
   DNSSEC on in Cloudflare and paste its DS record into Squarespace.

Going back is switching the nameservers back to Squarespace's.

Also check, once the zone is active:

- **No Access application covers `api.starfireaviation.com`** (Zero Trust → Access →
  Applications), including any wildcard such as `*.starfireaviation.com`. The maps can't sign in.
- **Bot Fight Mode is off** for the zone (Security → Bots). On the Free plan it can't be skipped
  for one hostname, and it would challenge the ESP32 map controllers.

## 1. Apply

```bash
kubectl apply -k deploy/k8s
```

```bash
kubectl -n weather get pods -w
```

```bash
kubectl -n weather logs deploy/weather --tail=20
```

Look for `listening`, then `updated` lines for `metars` (about 5,000 records), `tafs` (about
3,000) and `stations` (about 9,000). Pods turn ready as soon as the METARs are in.

From inside the cluster, before the tunnel exists:

```bash
kubectl -n weather port-forward svc/weather 8080:80
```

```bash
curl -s 'http://localhost:8080/v1/categories?ids=KLZU,KATL'
```

## 2. Tunnel hostname

Zero Trust → Networks → Tunnels → `k3s` → Public hostnames, add:

| Hostname | Service | Settings |
|---|---|---|
| `api.starfireaviation.com` | `https://traefik.kube-system.svc.cluster.local:443` | TLS: No TLS Verify on, Match SNI to Host on |

This creates the DNS record. Later services on `api.starfireaviation.com` need no new tunnel
hostname, only their own Ingress paths.

## 3. Cloudflare cache and rate limit

The service sends `Cache-Control: public, max-age=…` (60 s for METARs and categories, 5 min
for TAFs, 1 h for stations), so Cloudflare can answer repeat requests without reaching the Pis.

**Cache rule:** Caching → Cache Rules → Create rule:

- Name: `weather api`
- Custom filter expression:
  `(http.host eq "api.starfireaviation.com" and starts_with(http.request.uri.path, "/weather/v1/"))`
- Cache eligibility: **Eligible for cache**
- Edge TTL: **Use cache-control header if present, bypass cache if not**
- Browser TTL: **Respect origin**

The query string is part of the cache key by default, so `ids=KLZU` and `ids=KATL` are cached
separately.

**Rate limit:** Security → WAF → Rate limiting rules → Create rule (the Free plan allows one
rule for the zone, counting per IP over 10 seconds):

- Name: `api`
- Expression: `(http.host eq "api.starfireaviation.com")`
- When rate exceeds: **50 requests per 10 seconds**, per IP
- Action: **Block** for 10 seconds

A map asks once a minute per controller; even all ten hangar panels behind one IP stay far
below that.

## 4. Check (the Phase 3 "done when")

From a phone on cellular, or any machine off the home network:

1. `curl -s https://api.starfireaviation.com/weather/v1/metars/KLZU` returns KLZU's METAR.
2. Run `curl -sI 'https://api.starfireaviation.com/weather/v1/categories?ids=KLZU'` twice: the
   second shows `cf-cache-status: HIT`.
3. The ETag works through Cloudflare: send the first reply's `etag` back as `If-None-Match` and
   get a `304`.
4. `https://api.starfireaviation.com/weather/metrics` is a 404 (not routed).
5. No requests fail while a pod is deleted. In one terminal:

   ```bash
   while true; do curl -s -o /dev/null -w '%{http_code}\n' -H 'Cache-Control: no-cache' 'https://api.starfireaviation.com/weather/v1/status'; sleep 0.5; done
   ```

   and in another:

   ```bash
   kubectl -n weather delete pod "$(kubectl -n weather get pod -l app.kubernetes.io/name=weather -o name | head -1 | cut -d/ -f2)"
   ```

   Every line stays `200`.

## Updating

Each release publishes `ghcr.io/starfireaviation/weather:X.Y.Z`. Renovate opens a PR changing
`newTag` in `deploy/k8s/kustomization.yaml`; merge it and:

```bash
kubectl apply -k deploy/k8s
```

The rollout replaces one pod at a time and waits for readiness. To go back:

```bash
kubectl -n weather rollout undo deploy/weather
```

There is no database, so there are no migrations and no backups to take.

## When something is wrong

| Symptom | Look at |
|---|---|
| Pods never ready | `kubectl -n weather logs deploy/weather`: `upstream fetch failed` means the cluster can't reach aviationweather.gov |
| Data getting old (`ageMinutes` climbing, `stale: true`) | `/v1/status` shows each data set's last check, last change and last error; the service keeps serving what it has and retries sooner than usual (15 s for METARs) |
| 404 from Traefik | The Ingress host and paths; `kubectl -n weather get ingress weather` |
| 502 or 1033 from Cloudflare | The tunnel hostname and its service URL; is `cloudflared` running? |
| A sign-in page | An Access application covers the hostname; see step 0 |
| `403` or a challenge page | Bot Fight Mode, or the rate-limit rule |

## Not covered here

An outside uptime check (Phase 5). With no Access application in front, it can watch
`https://api.starfireaviation.com/weather/healthz` directly.
