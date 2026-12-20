# UniFi dashboard

A self-hosted dashboard for a UniFi OS console (built against a Dream Machine SE). It runs as one small container next to your other services. It reads the console's local API and shows everything live in the browser, with no cloud account involved.

| Screen | What's on it |
|---|---|
| **Overview** | WAN status (IPv4/IPv6, uptime, ISP), live download/upload with today's peaks, latency, clients online, 24 h throughput chart, top clients, recent events, gateway CPU/memory/temperature, device count and updates |
| **Clients** | Every connected client with IP, MAC, network/VLAN, the AP or switch port it's on, Wi-Fi band and signal, live traffic and uptime. Filter per network, search, sort, export CSV |
| **Devices** | A card per adopted device (firmware, update available, uptime, clients, CPU/memory) and a port map for each switch (link speed, PoE draw, PoE budget) |
| **Traffic & security** | Top traffic categories, speed-test history (with a threshold), IDS/IPS alerts with source country, IPS mode, events |

The page updates itself after each poll (server-sent events), so there is no refresh button. The backend polls the console once and caches the result, so ten open tabs cost the console nothing extra.

## How it reads the console

All access is read-only. There are two ways in, and you can configure both:

| | API key only | Read-only local user |
|---|---|---|
| Devices, clients, CPU/memory, WAN rate | ✓ | ✓ |
| ISP, latency, IPv6, gateway temperature | | ✓ |
| VLAN names, Wi-Fi band/signal, switch port per client | | ✓ |
| Switch port map and PoE | | ✓ |
| Traffic identification, IDS/IPS, events, speed tests | | ✓ |
| 24 h chart filled in straight after a restart | | ✓ |

The official Integration API only covers part of this, so for the full dashboard create a **local, view-only user**. When a user is set, it is used for all data.

**API key:** UniFi Network → Settings → Control Plane → Integrations → create API key.

**Read-only user:** UniFi OS → Admins & Users → Add admin → role **View Only** for Network, tick **Restrict to local access only**, no other apps. Don't use your own admin account, and don't use an account with two-factor (the dashboard can't answer the prompt).

Traffic categories need **Traffic Identification** turned on. Alerts need **Intrusion Prevention** on, and speed-test history needs scheduled speed tests (Network → Settings → Internet).

## Run it

The repo is private, so `curl` on a raw.githubusercontent.com link returns a "404: Not Found" page, which Docker then rejects with `non-string key at top level: 404`. Clone instead:

```bash
git clone https://github.com/westridaz/unifi-dashboard.git ~/docker/unifi-dashboard
cd ~/docker/unifi-dashboard
cp .env.example .env && chmod 600 .env   # fill in UNIFI_HOST and the key and/or user
docker login ghcr.io -u <github-user>     # token with read:packages; the image is private too
docker compose up -d
```

Then open `http://<host>:8082`. To build locally instead of pulling, replace the `image:` line with `build: .` and run `docker compose up -d --build`.

The image is multi-arch (amd64 and arm64), so a Raspberry Pi works too.

### Behind Nginx Proxy Manager

Add a proxy host to `http://<host>:8082`. The live updates use server-sent events. The app already sends `X-Accel-Buffering: no`, so NPM passes them through without extra config. Put an Access List on the proxy host, or set `DASH_USER`/`DASH_PASS`, because the dashboard lists every client on your network.

## Settings

All settings are environment variables, see [`.env.example`](.env.example).

| Variable | Default | |
|---|---|---|
| `UNIFI_HOST` | (required) | Console address, e.g. `https://192.168.1.1` |
| `UNIFI_SITE` | `default` | Legacy site name |
| `UNIFI_API_KEY` | | Integration API key |
| `UNIFI_USER` / `UNIFI_PASS` | | Local read-only user |
| `UNIFI_VERIFY_TLS` | `false` | Check the console's certificate |
| `POLL_INTERVAL` | `10s` | WAN, clients, devices |
| `SLOW_INTERVAL` | `60s` | Traffic categories, alerts, events, speed tests |
| `SPEEDTEST_THRESHOLD_MBPS` | `0` | Speed tests below this show red |
| `DASH_USER` / `DASH_PASS` | | Optional basic auth |
| `LISTEN` | `:8080` | Inside the container |
| `DATA_DIR` | `/data` | Where 24 h of throughput history is kept |

`GET /healthz` returns `ok`, and `GET /api/snapshot` returns everything the UI shows as JSON, in case you want to feed it to something else.

## Develop without a console

`cmd/mockconsole` is a fake console that serves made-up data on the same endpoints:

```bash
go run ./cmd/mockconsole &
UNIFI_HOST=http://127.0.0.1:9443 UNIFI_USER=demo UNIFI_PASS=demo DATA_DIR=./data \
  SPEEDTEST_THRESHOLD_MBPS=800 LISTEN=:8088 go run ./cmd/unifi-dashboard
# API-key mode: use UNIFI_API_KEY=demo instead of the user
```

Layout: `internal/unifi` (HTTP client for both APIs), `internal/collector` (polling, mapping to one snapshot, history), `internal/server` (API, SSE, basic auth), `web/static` (the UI, plain HTML/CSS/JS, built into the binary).

Pushes to `main` run vet and tests, then build `ghcr.io/westridaz/unifi-dashboard:latest`. Tags `vX.Y.Z` also get a version tag.

## Notes

- Field names on the older controller API shift between Network versions. Every section reports its own status, so if one endpoint changes, only that card says "Not available" and the rest keeps working.
- Inter and JetBrains Mono are bundled (SIL Open Font License, see `web/static/fonts`), so the page loads nothing from outside your network.
