# laundrybot

A TUI and MCP server for booking laundry slots on Aptus laundry-booking
portals. Browse the calendar, book or cancel slots, keep a rolling chain of
bookings topped up automatically, and mirror your bookings into your calendar
app via iCal.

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
| Tab / Shift+Tab    | Switch room                     |
| ←/→ or h/l         | Change week                     |
| r                  | Refresh                         |
| q / Esc            | Back / Quit                     |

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

## Headless mode

```bash
laundrybot --watch
```

Runs the auto-book schedule every 30s without the TUI — suited for a server,
a tmux session, or a launchd/systemd service. Requires auto-book to be
enabled in `schedule.json`.

## MCP server

```bash
laundrybot-mcp
```

Stdio MCP server exposing tools: `get_bookings`, `get_first_available`,
`get_booking_groups`, `get_week_calendar`, `book_slot`, `unbook_slot`.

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
