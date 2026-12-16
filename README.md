# laundrybot

A TUI and MCP server for booking laundry slots on Aptus laundry-booking
portals. Browse the calendar, book or cancel slots, keep a rolling chain of
bookings topped up automatically, watch a specific busy slot until it frees
up, and mirror your bookings into your calendar app via iCal.

> Set `APTUS_BASE_URL` to point at your portal.

## Install

```bash
go install github.com/iboqvist/laundrybot/cmd/laundrybot@latest
go install github.com/iboqvist/laundrybot/cmd/laundrybot-mcp@latest
```

(Binaries land in `$(go env GOBIN)`, defaulting to `~/go/bin`. Building from
source: `go build ./cmd/...`.)

## Setup

Set the portal URL and credentials via environment variables:

```bash
export APTUS_BASE_URL=https://portal.example.com/AptusPortal
export APTUS_USERNAME=...
export APTUS_PASSWORD=...
```

Or just run the TUI: it prompts on first launch and saves to your config dir
(`~/Library/Application Support/laundrybot/config.env` on macOS,
`$XDG_CONFIG_HOME/laundrybot/config.env` on Linux). Override the location
with `LAUNDRYBOT_CONFIG_DIR`.

## TUI

```bash
laundrybot
```

| Key                | Action                          |
| ------------------ | ------------------------------- |
| ↑/↓ or k/j         | Navigate                        |
| Enter              | Select / Book / Cancel          |
| w                  | Watch/unwatch unavailable slot  |
| Tab / Shift+Tab    | Switch room                     |
| ←/→ or h/l         | Change week                     |
| r                  | Refresh                         |
| q / Esc            | Back / Quit                     |

## Targeted slot watches

In the calendar, highlight an unavailable slot and press `w`. Laundrybot
checks it every 30 seconds and books it if it becomes free. Press `w` again
to remove the watch, or use **Manage watches** on the main menu. Watches are
stored in `watches.json` in the config directory and are also available
through the MCP tools `get_watches`, `add_watch`, and `remove_watch`.

Targeted watches take priority over the general Auto-book schedule. While at
least one watch is active, schedule top-ups pause so they cannot consume the
portal's remaining booking capacity. Auto-book resumes after the watches are
booked, removed, or expire.

## Auto-book schedule

Auto-book maintains a rolling chain of bookings: it keeps `targetBookings`
upcoming slots, each at least `spacingDays` after the previous one. A slot
stops counting the moment it starts (Aptus only counts not-yet-started
bookings toward its concurrency limit), which is exactly when the next link
in the chain gets booked.

With `targetBookings: 2` and `spacingDays: 3`: it's Friday and your next slot
is Saturday → a slot is booked for Tuesday. When Saturday's slot starts → a
slot is booked for the following Friday. And so on, forever.

Select "Auto-book" on the main menu to open the settings editor: toggle it
on/off, dial the numbers and time bounds with ←/→, and check/uncheck rooms
and weekdays with space. Esc saves and, if enabled, runs a top-up pass
immediately. The same preferences live in `schedule.json` in the config dir
for hand editing:

```json
{
  "enabled": true,
  "targetBookings": 2,
  "spacingDays": 3,
  "rooms": ["Tvättstuga 2"],
  "groups": ["Grupp 2", "Grupp 3"],
  "earliestStart": "16:00",
  "latestStart": "22:00",
  "weekdays": []
}
```

Empty fields mean "no constraint". `rooms`/`groups` match room names
case-insensitively (substrings are fine), `earliestStart`/`latestStart` bound
the slot's start time, and `weekdays` accepts English or Swedish day names
(`["mon", "lör"]`). Note that Aptus portals cap concurrent bookings
server-side (2 per user on the deployment this was tested against), so keep
`targetBookings` within your portal's limit.

## Calendar integration

Active bookings are mirrored to `bookings.ics` in the config dir whenever
they change (including auto-booked ones, in both the TUI and headless mode).
Import it into your calendar app, or subscribe to it with any tool that
watches the file. Event UIDs are stable, so re-imports update events instead
of duplicating them.

On macOS, bookings can also be pushed straight into Calendar.app. Set

```bash
LAUNDRYBOT_CALENDAR=Laundrybot
```

in `config.env` (or the environment) and laundrybot maintains a calendar
with that name via AppleScript: it is created if missing and its contents
are fully replaced on every update — so dedicate it to laundrybot. The first
push triggers a macOS automation prompt ("laundrybot wants to control
Calendar"); if you deny it, allow it later under System Settings → Privacy &
Security → Automation.

## Telegram notifications

laundrybot can message you on Telegram when a watched or auto-booked slot is
booked (in both the TUI and headless mode). Create a bot with
[@BotFather](https://t.me/BotFather), send your new bot any message, then
find your chat id in the `chat.id` field of
`https://api.telegram.org/bot<token>/getUpdates`. Set both in `config.env`
(or the environment):

```bash
LAUNDRYBOT_TELEGRAM_TOKEN=123456:ABC-your-bot-token
LAUNDRYBOT_TELEGRAM_CHAT_ID=123456789
```

A failed notification is reported as a warning and never affects booking.

ntfy is supported as an alternative (or in addition):

```bash
LAUNDRYBOT_NTFY_URL=http://ntfy            # server base URL
LAUNDRYBOT_NTFY_TOPIC=laundrybot-abc123   # topic to publish to
LAUNDRYBOT_NTFY_TOKEN=tk_...              # optional bearer token
```

## Headless mode

```bash
laundrybot --watch
```

Checks targeted watches and the auto-book schedule every 30s without the TUI
— suited for a server, a tmux session, or a launchd/systemd service. It exits
after all watches resolve when Auto-book is off; with Auto-book enabled it
keeps running. State files are re-read every poll, so edits apply within 30s.

## Server mode and client mode

```bash
laundrybot --serve
```

Server mode runs the headless poller **and** an HTTP API for TUI/MCP
clients. Clients authenticate with a bearer token:

```bash
export LAUNDRYBOT_SERVER_TOKEN=$(openssl rand -hex 32)
laundrybot --serve   # listens on $LAUNDRYBOT_LISTEN, default 127.0.0.1:8080
```

The API speaks plaintext HTTP and binds to loopback by default. To serve
remote clients, put it behind a TLS-terminating reverse proxy (e.g. Caddy)
and set `LAUNDRYBOT_LISTEN=:8080` only on an internal or container network —
never expose the plaintext listener directly.

The API (all routes under `/api`, all requiring the token):

| Route                    | Purpose                                 |
| ------------------------ | --------------------------------------- |
| `GET /api/ping`          | connectivity + token check              |
| `GET /api/bookings`      | current + past bookings                 |
| `GET /api/slots`         | first available slots (`?count=`)       |
| `GET /api/groups`        | bookable rooms                          |
| `GET /api/calendar`      | week calendar (`?group_id=&pass_date=`) |
| `POST /api/book`         | book a slot                             |
| `POST /api/unbook`       | cancel a booking                        |
| `GET /api/watches`       | list targeted watches                   |
| `POST /api/watches`      | add a watch (returns the new list)      |
| `DELETE /api/watches`    | remove by index (`?index=`)             |
| `POST /api/watches/remove` | remove watches by value (used by pollers) |
| `GET`/`PUT /api/schedule` | read / update the auto-book schedule   |

To use it, set on the client machine:

```bash
LAUNDRYBOT_SERVER=https://laundrybot.example.com
LAUNDRYBOT_SERVER_TOKEN=...
```

With `LAUNDRYBOT_SERVER` set, the TUI, `--watch`, and `laundrybot-mcp` run
as thin clients: the server owns the portal session, the proxy (if the
portal is geo-restricted), the watches, and the auto-book schedule; the
client's local `watches.json`/`schedule.json` are ignored. Unset it to talk
to the portal directly. In client mode a failed login means the server URL
or token is wrong — the TUI cannot re-prompt for portal credentials.

The server stays up even with nothing to monitor, so clients can add
watches or enable auto-book at any time; changes apply on the next 30s
poll.

## Server deployment (Podman / Docker)

The `Dockerfile` builds a minimal image that runs headless mode against a
bind-mounted config directory:

```bash
docker build -t localhost/laundrybot:latest .
docker run -d --restart always \
  -v /srv/laundrybot/data:/config \
  -e LAUNDRYBOT_LISTEN=:8080 \
  -e HTTPS_PROXY=http://proxy:8080 \
  localhost/laundrybot:latest
```

The data directory holds `config.env` (mode 0600), `schedule.json`,
`watches.json`, and the exported `bookings.ics`. For server mode add
`LAUNDRYBOT_SERVER_TOKEN` and run the container with `--serve`. The image
defaults to `TZ=Europe/Stockholm` so slot times match the portal. If the portal is
geo-restricted, point `HTTPS_PROXY` at a proxy on the same container
network; the Go HTTP client honours `HTTPS_PROXY`/`NO_PROXY`. With Auto-book
enabled the poller runs forever; with only watches it exits once they all
resolve (`--serve` never exits).

## MCP server

```bash
laundrybot-mcp
```

Stdio MCP server exposing tools: `get_bookings`, `get_first_available`,
`get_booking_groups`, `get_week_calendar`, `book_slot`, `unbook_slot`,
`get_watches`, `add_watch`, `remove_watch`.

Add to Claude Desktop / Claude Code:

```json
{
  "mcpServers": {
    "laundrybot": {
      "command": "laundrybot-mcp",
      "env": {
        "APTUS_BASE_URL": "https://portal.example.com/AptusPortal",
        "APTUS_USERNAME": "...",
        "APTUS_PASSWORD": "..."
      }
    }
  }
}
```

Or, against a `--serve` instance: set `LAUNDRYBOT_SERVER` and
`LAUNDRYBOT_SERVER_TOKEN` instead of the `APTUS_*` variables.

## Security note

The Aptus login form posts your password as both plaintext (`Password`) and
XOR-with-salt obfuscated (`PwEnc`); the salt is delivered as a hidden form
field on the same page. This is closer to a checksum than encryption — the
real protection is HTTPS. laundrybot mirrors that protocol because the server
requires it.

Saved credentials live at `config.env` mode `0600` in your config dir. If
that's not acceptable for you, set `APTUS_USERNAME`/`APTUS_PASSWORD` in your
shell's secret manager and don't use the interactive save.

## License

MIT
