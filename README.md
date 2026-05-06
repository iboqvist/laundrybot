# laundrybot

A TUI and MCP server for booking laundry slots on Aptus laundry-booking
portals. Browse the calendar, book or cancel slots, and queue "watches"
that auto-book when an unavailable slot frees up.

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
| w                  | Watch slot (auto-book when free)|
| Tab / Shift+Tab    | Switch room                     |
| ←/→ or h/l         | Change week                     |
| r                  | Refresh                         |
| q / Esc            | Back / Quit                     |

## Headless watch mode

```bash
laundrybot --watch
```

Polls every 30s and auto-books any watched slot that frees up. Exits when all
watches are resolved or expired.

## MCP server

```bash
laundrybot-mcp
```

Stdio MCP server exposing tools: `get_bookings`, `get_first_available`,
`get_booking_groups`, `get_week_calendar`, `book_slot`, `unbook_slot`,
`get_watches`, `add_watch`, `remove_watch`. Watches set via MCP share state
with the TUI and the headless poller.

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
