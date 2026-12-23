# UniFi dashboard

A self-hosted dashboard for a UniFi OS console (built against a Dream Machine SE). It runs as one small container next to your other services. It reads the console's local API and shows everything live in the browser, with no cloud account involved.

| Screen | What's on it |
|---|---|
| **Overview** | WAN and LTE backup status, live download/upload with today's peaks, latency, clients online, throughput chart (1 h to 30 d, values on hover, LTE periods marked), top clients, recent events, gateway CPU/memory/temperature, device count and updates |
| **Clients** | Every connected client with IP, MAC, network/VLAN, the AP or switch port it's on, Wi-Fi band and signal, live traffic and uptime. Filter per network, search, sort, export CSV. Click one for its page: traffic and Wi-Fi signal over the last 24 h, and what the system log says about it (connects, roams, blocks) |
| **Devices** | A card per adopted device (firmware, update available, uptime, clients, CPU/memory). Click one for its detail page: an access point's radios (channel, width, utilisation, clients, satisfaction), Wi-Fi networks and clients; a switch's ports (link speed, traffic in/out, PoE, errors, what is plugged in, uplink) |
| **Topology** | A live map: internet connections → gateway → switches → access points → clients. Dots move along the lines with the traffic, a failed line or device turns red, a standby LTE link is dashed. Click anything for details, open a device to see its clients, search, zoom, full screen; a list layout for phones |
| **Networks** | Every network/VLAN with its subnet, clients (Wi-Fi/wired), live traffic and traffic this session; click one for its clients |
| **Traffic & security** | Top traffic categories, speed-test history (with a threshold), IDS/IPS alerts, IPS mode, firewall blocks of the last 24 h (per hour, most blocked devices, policies, destinations), events, notifications |
| **LTE backup** | From the Overview's mobile-backup card: status, failovers in the last 30 days with their duration, and signal strength and quality over 24 h / 7 d / 30 d |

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

```bash
mkdir -p ~/docker/unifi-dashboard && cd ~/docker/unifi-dashboard
curl -fsSLO https://raw.githubusercontent.com/westridaz/unifi-dashboard/main/docker-compose.yml
curl -fsSL https://raw.githubusercontent.com/westridaz/unifi-dashboard/main/.env.example -o .env
chmod 600 .env && nano .env    # UNIFI_HOST and the key and/or user
docker compose up -d
```

Then open `http://<host>:8082`. The image is multi-arch (amd64 and arm64), so a Raspberry Pi works too.

### Updating

```bash
docker compose pull && docker compose up -d
```

`latest` follows the newest release. The sidebar shows the version that runs and links to a newer release when there is one. To stay on one version, set the image to e.g. `ghcr.io/westridaz/unifi-dashboard:0.1.0` (or `:0.1` for its fixes only).

The image must be public for anonymous pulls: on GitHub, open the package → **Package settings** → **Change visibility** → Public. Until then, `docker login ghcr.io` with a token that has `read:packages`.

### Releasing (maintainer)

Push a tag; GitHub Actions tests, builds the multi-arch image (`:0.1.0`, `:0.1`, `:latest`) and creates the GitHub release with notes:

```bash
git tag v0.1.1 && git push origin v0.1.1
```

Every push to `main` also builds `:main` for trying out changes before a release.

### Behind Nginx Proxy Manager

Add a proxy host to `http://<host>:8082`. The live updates use server-sent events. The app already sends `X-Accel-Buffering: no`, so NPM passes them through without extra config. Put an Access List on the proxy host, or set `DASH_USER`/`DASH_PASS`, because the dashboard lists every client on your network.

## Notifications

The dashboard can tell you when something changes:

| Event (`NOTIFY_EVENTS`) | When |
|---|---|
| `failover` | Traffic switches to the LTE backup, and back (with how long it was on LTE) |
| `wan` | The main line is down for the grace period (when there's no failover message already) |
| `lte` | The LTE backup can't reach the internet for 5× the grace period, so a failure of the main line would take you offline |
| `device` | A UniFi device is offline for the grace period, and when it's back |
| `threat` | New high-severity IDS/IPS detections, one message per poll |
| `console` | The dashboard can't read the console for 2× the grace period, and when it can again |
| `update` | A firmware update for a device, or a new dashboard release (each once) |

Channels, each used when filled in (see [`.env.example`](.env.example)):

- **ntfy:** `NOTIFY_NTFY_URL` is the full topic URL (ntfy.sh or your own server), with an optional access token.
- **Telegram:** a bot token from @BotFather and the chat id.
- **E-mail:** any SMTP server, with STARTTLS (587), TLS (465) or none.
- **Apprise:** an [Apprise API](https://github.com/caronc/apprise-api) server, which turns one message into Discord, Signal, Pushover, Slack and many more. `docker-compose.yml` has it ready to uncomment.
- **Webhook:** a JSON POST to any URL.

Nothing is sent when the dashboard starts: it first takes stock, then reports changes. Set `PUBLIC_URL` to the dashboard's address so messages link to it. **Traffic & security → Notifications** shows the channels, the last messages with their delivery result, and a **Send test** button.

## AdGuard Home

Set `ADGUARD_URL` to show DNS on **Traffic & security**: queries, blocked share, average time, the busiest clients (named after your UniFi clients by IP, and linked) and the most queried and blocked domains. Each client page also shows its DNS queries.

It reads `/control/stats`, so point it at either:

- **AdGuard Admin (aa)**, for your whole fleet in one: `ADGUARD_URL=https://aa.example.lan`, with an aa user (a viewer is enough). This uses aa's AdGuard-compatible API (`HA_COMPAT_ENABLED`, on by default).
- **One AdGuard Home**: `ADGUARD_URL=http://10.0.0.53:3000`, with its web login.

Clients only show up by name when AdGuard sees their real IP, so not behind a DNS forwarder on the gateway.

## Prometheus and Grafana

`/metrics` gives everything in the Prometheus text format: WAN and each internet connection (up, active, latency, rates), LTE signal (RSRP, RSRQ, RSSI, SINR), gateway CPU/memory/temperature, clients per network with their traffic, every device (up, CPU, memory, uptime, clients, update available), every switch port (link, speed, traffic, PoE, errors), every radio (utilisation, clients), threats, firewall blocks, the last speed test and, with AdGuard set up, DNS queries (`unifi_dns_*`). Add `METRICS_CLIENTS=true` for one series per client (traffic and signal); that's many series on a big network, so it's off by default.

```yaml
scrape_configs:
  - job_name: unifi
    scrape_interval: 30s
    static_configs:
      - targets: ["dash:8082"]
    # basic_auth: { username: …, password: … }   # when DASH_USER is set
```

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
| `DATA_DIR` | `/data` | Where the throughput history is kept (`history.csv`, one line per minute) |
| `HISTORY_DAYS` | `30` | How many days of WAN and LTE history to keep (30 days ≈ 3 MB). Per-client history is always 24 h (`clients.gob.gz`) |
| `UPDATE_CHECK` | `true` | Show in the sidebar when a newer release exists (asks GitHub every 6 h) |
| `ADGUARD_URL` | – | AdGuard Home or AdGuard Admin, for DNS statistics |
| `ADGUARD_USER` / `ADGUARD_PASS` | – | Its login |
| `ADGUARD_VERIFY_TLS` | `true` | Set `false` for a self-signed certificate |
| `METRICS` | `true` | Serve `/metrics` for Prometheus |
| `METRICS_CLIENTS` | `false` | Include one series per client in `/metrics` |
| `DEBUG` | `false` | Enables `/api/debug/probe` |

`GET /healthz` returns `ok`, and `GET /api/snapshot` returns everything the UI shows as JSON, in case you want to feed it to something else.

### When a section says "Not available"

UniFi moves endpoints between Network versions. Set `DEBUG=true`, restart, and open `/api/debug/probe`: it lists which console endpoints answer, with status codes and field names only (no values). That output is what's needed to support a new firmware. Set it back to `false` afterwards.

## Develop without a console

`cmd/mockconsole` is a fake console that serves made-up data on the same endpoints:

```bash
go run ./cmd/mockconsole &
UNIFI_HOST=http://127.0.0.1:9443 UNIFI_USER=demo UNIFI_PASS=demo DATA_DIR=./data \
  SPEEDTEST_THRESHOLD_MBPS=800 LISTEN=:8088 go run ./cmd/unifi-dashboard
# API-key mode: use UNIFI_API_KEY=demo instead of the user
```

`internal/collector/testdata/udmse` holds anonymised answers from a real UDM SE on UniFi OS 6 / Network 9+ (LTE backup only in the uptime stats, threats in the system log, traffic via `v2/traffic`). `go test ./...` runs the collector against them, so changes can't silently break that firmware.

Layout: `internal/unifi` (HTTP client for both APIs), `internal/collector` (polling, mapping to one snapshot, history), `internal/server` (API, SSE, basic auth), `web/static` (the UI, plain HTML/CSS/JS, built into the binary).

Pushes to `main` run vet and tests, then build `:main`. Tags `vX.Y.Z` build the release images (see Releasing).

## Notes

- Field names on the older controller API shift between Network versions. Every section reports its own status, so if one endpoint changes, only that card says "Not available" and the rest keeps working.
- The look follows AdGuard Admin (aa): the same colours, light and dark theme (Automatic switches by the clock, 07:00–19:00 light), sidebar, cards and badges, so the tools read as one suite. It uses the system font and loads nothing from outside your network.
