
<h1 align="center">Kernus</h1>

<p align="center">
  <strong>Catch every Docker crash with the last 100 log lines before the container disappears.</strong><br/>
  Single-binary Go monitoring, local SQLite history, interactive SSH TUI, embedded Web UI, and 8 native alert channels.
</p>

<p align="center">
  <a href="#quick-start">Quick Start</a> ·
  <a href="#real-world-scenarios">Scenarios</a> ·
  <a href="#notification-channels">Notifiers</a> ·
  <a href="#docker-labels">Docker Labels</a> ·
  <a href="#cli-and-tui-reference">CLI &amp; TUI</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#faq">FAQ</a>
</p>
<img width="800" height="449" align="center" alt="kernus-launch-en-ezgif com-video-to-gif-converter" src="https://github.com/user-attachments/assets/67e37125-2bfa-4d53-aea4-6132d9408a2f" />

---

## The 03:14 AM problem

A container hits its memory limit at 3:14 AM. Docker kills it with `exit 137`, starts a fresh one, and deletes the old container along with its logs. At 8:00 AM, a customer sends you a screenshot of a broken checkout page. You run `docker ps`, see everything green, and have nothing to debug.

You could deploy Prometheus, Grafana, Loki, Promtail, and Alertmanager to catch it next time. That stack eats 1.4 GB of RAM and takes an afternoon to wire up just to watch a handful of containers on a VPS.

**Kernus takes a different path.** It runs as one static Go binary (~20 MB of RAM) mounted read-only to `/var/run/docker.sock:ro`. The instant Docker emits a `die` or `oom` event, Kernus grabs the exit code, freezes the **last 100 lines of container logs** into a local SQLite file, and delivers the crash report straight to your WhatsApp, Discord, Slack, Telegram, or email.

```text
[Kernus][CRITICAL] payments-api — oom_kill (prod-vps-01)
Container payments-api exited with code=137 (oom_killed)

2026-12-03T03:14:01Z [info]  POST /webhooks/stripe (body: 68MB)
2026-12-03T03:14:01Z [fatal] runtime: out of memory
2026-12-03T03:14:01Z         main.handleWebhook(...) internal/webhook/handler.go:19

Host: prod-vps-01 | Container: payments-api | Exit: 137 (oom_killed)
```

You wake up with the exact file and line number already waiting in your pocket.

---

## Quick Start

### Option 1: Docker Compose (recommended)

Create a `docker-compose.yml` file:

```yaml
services:
  kernus:
    image: ghcr.io/morsev/kernus:latest
    container_name: kernus
    restart: unless-stopped
    ports:
      - "8080:8080"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - kernus_data:/data

volumes:
  kernus_data:
```

Start it:

```bash
docker compose up -d
```

Open `http://localhost:8080`, create your local admin password, add a notification channel (Discord, Slack, WhatsApp, Telegram, Resend, SMTP, Twilio, or Webhook), and click **Send Test Alert**.

### Option 2: GitOps with `kernus.yaml`

Prefer declarative config checked into Git? Copy [`kernus.example.yaml`](kernus.example.yaml) to `kernus.yaml`, mount it read-only, and let Kernus expand `${ENV_VAR}` placeholders at startup:

```yaml
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - ./kernus.yaml:/etc/kernus/kernus.yaml:ro
      - kernus_data:/data
    command: ["run", "-c", "/etc/kernus/kernus.yaml"]
```

### Option 3: Try it without Docker (Mock Mode)

Want to explore the Web UI, TUI, and alert pipeline before connecting to a production host?

```bash
kernus run --mock --web :8080
```

---

## Real-World Scenarios

Kernus is designed around the failure modes that actually wake engineers up.

### 1. Silent OOM kills and crashes (`exit 137`, `exit 1`)
Docker's `EventWatcher` streams `die` and `oom` events in real time. Before `restart: always` or `docker rm` destroys the dead container, Kernus classifies the exit code (`oom_killed`, `app_crashed`, `force_killed`), captures the **last 100 log lines**, writes the incident to local SQLite, and dispatches alerts to every enabled channel.

### 2. Accidental `docker stop` vs. fast CI redeploys
By default, a clean `exit 0` from a scheduled stop does not page you. For critical databases or APIs that must always stay up, add two Docker labels:

```yaml
services:
  postgres:
    image: postgres:16
    labels:
      - "kernus.down=true"
      - "kernus.down.grace=30s"
```

If your CI pipeline stops and recreates `postgres` in 12 seconds, Kernus stays quiet. If the container stays down past 30 seconds, Kernus alerts your team and sends a recovery message once it comes back online.

### 3. Gradual CPU/memory leaks and full disks
Brief 5-second CPU spikes during a deploy should never trigger an alert. Threshold rules require the metric to stay above the limit for a sustained `for` window:

```yaml
rules:
  cpu_percent:
    enabled: true
    threshold: 85
    for: 2m
  memory_percent:
    enabled: true
    threshold: 90
    for: 2m
  host_disk_percent:
    enabled: true
    threshold: 85
    for: 5m
```

### 4. Crash loops (`on_restart_loop`)
A broken environment variable can leave a container restarting every 10 seconds for hours. Kernus tracks restart timestamps per container and alerts when a service crosses your threshold (default: 3 restarts within 5 minutes), then enforces a `cooldown` window so your chat stays readable.

### 5. Headless servers and SSH-only workflows
If you prefer to keep port `8080` closed, run Kernus completely headless:

```bash
kernus run -c /etc/kernus/kernus.yaml --web ""
```

Everything available in the Web UI is also available over SSH: live metrics in `kernus see`, stored crash logs in `kernus incidents show <id>`, encrypted notifier management in `kernus notify add`, rule updates in `kernus config rules`, and YAML export in `kernus config export`.

### 6. Production security on shared hosts
- **Read-only Docker socket:** Kernus only needs `/var/run/docker.sock:ro` to monitor containers, read stats, and capture logs.
- **Encrypted local vault:** Notifier secrets added via Web UI or CLI are encrypted at rest in SQLite with **AES-256-GCM**.
- **Hardened Web UI:** Admin passwords use `bcrypt`, session cookies are signed with HMAC-SHA256 (`HttpOnly`, `SameSite=Lax`), login attempts are rate-limited, and outbound webhooks support `X-Kernus-Signature` (HMAC-SHA256).

---

## Notification Channels

Kernus ships with 8 built-in HTTP/SMTP clients compiled directly into the binary.

| Channel | Type | Best For |
| :--- | :--- | :--- |
| **Discord** | `discord` | Color-coded embeds with exit reason and log snippets |
| **Slack** | `slack` | Team incident channels via Incoming Webhooks |
| **WhatsApp Cloud API** | `whatsapp_cloud` | Direct mobile alerts via Meta Graph API (`v21.0`, templates or text) |
| **Telegram** | `telegram` | Instant Markdown alerts via Bot API |
| **Resend** | `resend` | Clean HTML + plain-text crash emails with log tails |
| **SMTP** | `smtp` | Gmail, Amazon SES, Postmark, Mailgun, or internal relays (`starttls` / `tls` / `none`) |
| **Twilio** | `twilio` | SMS or WhatsApp (`whatsapp:+...`) with optional `ContentSid` templates |
| **Webhook** | `webhook` | Raw JSON `Alert` payload + optional `X-Kernus-Signature` for n8n, Make, or custom pipelines |

Example `notifiers` block in `kernus.yaml`:

```yaml
notifiers:
  - name: ops-discord
    type: discord
    enabled: true
    webhook_url: "${DISCORD_WEBHOOK_URL}"

  - name: ops-slack
    type: slack
    enabled: true
    webhook_url: "${SLACK_WEBHOOK_URL}"

  - name: oncall-whatsapp
    type: whatsapp_cloud
    enabled: true
    phone_number_id: "${WA_PHONE_NUMBER_ID}"
    access_token: "${WA_ACCESS_TOKEN}"
    to: ["5511999999999"]

  - name: ops-email
    type: resend
    enabled: true
    api_key: "${RESEND_API_KEY}"
    from: "alerts@yourdomain.com"
    to: ["oncall@yourdomain.com"]
```

Verify every channel before going live:

```bash
kernus validate -c kernus.yaml
kernus notify test -c kernus.yaml
kernus notify test -c kernus.yaml --channel ops-discord
```

---

## Docker Labels

Override alerting rules per container right inside your `docker-compose.yml`:

| Label | Example | Behavior |
| :--- | :--- | :--- |
| `kernus.down` | `"true"` | Alert even when a container stops cleanly (`exit 0`) or is removed, plus send a recovery alert on restart |
| `kernus.down.grace` | `"30s"` | Wait this duration before alerting on `kernus.down` so fast redeploys stay silent |
| `kernus.ignore` | `"true"` | Exclude this container from monitoring and alerts |
| `kernus.cpu.threshold` | `"95"` | Override the global CPU threshold (%) for this container |
| `kernus.memory.threshold` | `"92"` | Override the global memory threshold (%) for this container |
| `kernus.severity` | `"critical"` | Override alert severity (`critical`, `warning`, `info`) |

---

## CLI and TUI Reference

Every operation you can do in the Web UI is also a first-class CLI command.

### Daemon and Interactive TUI

```bash
# Start monitoring daemon + Web UI on :8080
kernus run -c kernus.yaml

# Start headless (no Web UI)
kernus run -c kernus.yaml --web ""

# Launch the interactive Zinc TUI over SSH (keys: s start, t stop, p pause, / filter, f running-only, q quit)
kernus see
```

### Incidents and Captured Logs (SQLite)

```bash
# List recent crashes, OOM kills, and alerts
kernus incidents list --data ./data/kernus.db

# Filter incidents for one service
kernus incidents list --container payments-api

# Inspect full incident details and the last 100 captured log lines
kernus incidents show <incident-id-prefix>
```

### Notification Channels (SQLite + YAML)

```bash
# List channels stored in local SQLite
kernus notify ls

# Add an encrypted Slack or Discord webhook directly from the terminal
kernus notify add --name ops-discord --type discord --webhook-url "https://discord.com/api/webhooks/..."

# Send a live test alert to one or all enabled channels
kernus notify test -c kernus.yaml --channel ops-discord

# Remove a stored channel
kernus notify rm ops-discord
```

### Rules, YAML Export, and Local Auth

```bash
# Inspect or update alerting thresholds in SQLite
kernus config rules --cpu 90 --memory 92 --disk 85 --oom=true

# Export your current SQLite rules and notifiers to a declarative kernus.yaml
kernus config export -o kernus.yaml

# Create or reset the local Web UI admin password
kernus auth reset-password --username admin --password "your-strong-password"
```

---

## Configuration

### Environment Variables

| Variable | Description | Default |
| :--- | :--- | :--- |
| `KERNUS_HOST` | Override reported hostname | OS hostname |
| `KERNUS_INTERVAL` | Metric collection interval (`10s`, `15s`, `30s`) | `15s` |
| `KERNUS_WEB_ENABLED` | Enable embedded Web UI (`true` / `false`) | `true` |
| `KERNUS_WEB_ADDR` | HTTP bind address | `:8080` |
| `KERNUS_DB_PATH` | SQLite database file path | `./data/kernus.db` |
| `KERNUS_SECRET_KEY` | AES-256 encryption key for saved notifier secrets | Auto-generated in DB |
| `KERNUS_DOCKER_HOST` | Custom Docker daemon socket or TCP URL | Local Docker socket |
| `KERNUS_ALL_CONTAINERS` | Include stopped containers (`true` / `false`) | `true` |
| `KERNUS_NAME_PREFIXES` | Comma-separated container name prefixes to watch | All containers |

---

## Why Kernus vs. a Full Observability Stack?

| | Kernus | Prometheus + Grafana + Loki + Alertmanager |
| :--- | :--- | :--- |
| **Containers to deploy** | 1 | 4 to 5 |
| **Typical RAM usage** | ~20 MB | 1.2 to 1.8 GB |
| **External database** | Embedded SQLite | TSDB + object/disk chunks + Postgres |
| **Crash log tail before `docker rm`** | Automatic (last 100 lines) | Requires log shipper + retention tuning |
| **WhatsApp / Discord / Resend alerts** | Built-in | Requires custom webhook bridges |
| **Time to first alert** | Under 60 seconds | Hours |

If you run a multi-cluster Kubernetes platform with hundreds of microservices and custom PromQL dashboards, use Prometheus and Grafana. If you run Docker on a VPS, dedicated server, or home lab and want instant, reliable crash alerts with log context in 20 MB of RAM, Kernus was built for you.

---

## FAQ

**Does Kernus phone home or require a cloud account?**
No. Everything runs locally on your host. Your logs, rules, and credentials stay in your local SQLite file and `kernus.yaml`.

**What happens if Docker restarts while Kernus is running?**
Kernus detects the dropped socket connection and automatically reconnects to the Docker daemon with backoff.

**Can I run Kernus on ARM servers (Raspberry Pi, Oracle Cloud, AWS Graviton)?**
Yes. Kernus compiles as a pure Go binary (`CGO_ENABLED=0`) and builds multi-arch images for both `linux/amd64` and `linux/arm64`.

---

## Building from Source

Requires Go 1.24+.

```bash
git clone https://github.com/morsev/kernus.git
cd kernus

CGO_ENABLED=0 go build -o kernus .
go test -v ./...
```

## License

MIT — see [LICENSE](LICENSE).
