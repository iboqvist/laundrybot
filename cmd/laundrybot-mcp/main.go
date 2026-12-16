// Command laundrybot-mcp exposes the Aptus client as an MCP server over stdio,
// so an LLM agent can read bookings, browse the calendar, book/cancel slots,
// and manage targeted watches.
//
// With LAUNDRYBOT_SERVER set it runs as a client of a laundrybot server
// (see laundrybot --serve); otherwise it talks to the portal directly.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/config"
	"github.com/iboqvist/laundrybot/internal/remote"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func main() {
	var client aptus.API
	var store state.Store
	if serverURL := os.Getenv("LAUNDRYBOT_SERVER"); serverURL != "" {
		rc := remote.New(serverURL, os.Getenv("LAUNDRYBOT_SERVER_TOKEN"))
		client, store = rc, rc
	} else {
		baseURL := os.Getenv("APTUS_BASE_URL")
		username := os.Getenv("APTUS_USERNAME")
		password := os.Getenv("APTUS_PASSWORD")
		if baseURL == "" || username == "" || password == "" {
			fmt.Fprintln(os.Stderr, "APTUS_BASE_URL, APTUS_USERNAME, and APTUS_PASSWORD must be set (or LAUNDRYBOT_SERVER for client mode)")
			os.Exit(1)
		}
		watchesPath, err := config.WatchesPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "config dir: %v\n", err)
			os.Exit(1)
		}
		client = aptus.NewClient(baseURL, username, password)
		store = &state.File{WatchesPath: watchesPath}
	}

	srv := server.NewMCPServer("laundrybot", "1.0.0", server.WithToolCapabilities(true))
	registerTools(srv, client, store)

	if err := server.ServeStdio(srv); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

func registerTools(s *server.MCPServer, client aptus.API, store state.Store) {
	s.AddTool(
		mcp.NewTool("get_bookings",
			mcp.WithDescription("Get your current and past laundry bookings."),
		),
		getBookingsHandler(client),
	)

	s.AddTool(
		mcp.NewTool("get_first_available",
			mcp.WithDescription("Find the first available laundry slots across all rooms."),
			mcp.WithNumber("count", mcp.Description("Number of slots to return (default 10, max 50)")),
		),
		getFirstAvailableHandler(client),
	)

	s.AddTool(
		mcp.NewTool("get_booking_groups",
			mcp.WithDescription("List bookable laundry rooms (groups)."),
		),
		getBookingGroupsHandler(client),
	)

	s.AddTool(
		mcp.NewTool("get_week_calendar",
			mcp.WithDescription("Get the weekly booking calendar for a specific room. Shows free / your-booking / unavailable status per slot."),
			mcp.WithNumber("booking_group_id", mcp.Required(),
				mcp.Description("Booking group ID (from get_booking_groups)")),
			mcp.WithString("pass_date",
				mcp.Description("Any date within the week (YYYY-MM-DD). Omit for current week.")),
		),
		getWeekCalendarHandler(client),
	)

	s.AddTool(
		mcp.NewTool("book_slot",
			mcp.WithDescription("Book a free laundry slot. Use get_week_calendar or get_first_available to obtain pass_no/pass_date/group_id."),
			mcp.WithNumber("pass_no", mcp.Required(), mcp.Description("Pass number from the calendar slot")),
			mcp.WithString("pass_date", mcp.Required(), mcp.Description("Pass date (YYYY-MM-DD)")),
			mcp.WithNumber("booking_group_id", mcp.Required(), mcp.Description("Booking group ID for the room")),
		),
		bookSlotHandler(client),
	)

	s.AddTool(
		mcp.NewTool("unbook_slot",
			mcp.WithDescription("Cancel an existing booking."),
			mcp.WithNumber("booking_id", mcp.Required(), mcp.Description("Booking ID (from get_bookings)")),
		),
		unbookSlotHandler(client),
	)

	s.AddTool(
		mcp.NewTool("get_watches",
			mcp.WithDescription("List targeted slot watches. Watches auto-book an unavailable slot if it frees up."),
		),
		getWatchesHandler(store),
	)

	s.AddTool(
		mcp.NewTool("add_watch",
			mcp.WithDescription("Watch one unavailable slot. The TUI or headless poller will auto-book it if it becomes free."),
			mcp.WithNumber("group_id", mcp.Required(), mcp.Description("Booking group ID for the room")),
			mcp.WithString("group_name", mcp.Required(), mcp.Description("Human-readable group name")),
			mcp.WithString("target_date", mcp.Required(), mcp.Description("Slot date (YYYY-MM-DD)")),
			mcp.WithString("time_slot", mcp.Required(), mcp.Description("Time range, e.g. '07:00 - 10:00'")),
		),
		addWatchHandler(store),
	)

	s.AddTool(
		mcp.NewTool("remove_watch",
			mcp.WithDescription("Remove a targeted watch by its zero-based index from get_watches."),
			mcp.WithNumber("index", mcp.Required(), mcp.Description("Watch index to remove")),
		),
		removeWatchHandler(store),
	)
}

// ── Handlers ──────────────────────────────────────────────────────────────

func getBookingsHandler(client aptus.API) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		bookings, err := client.GetMyBookings(ctx)
		if err != nil {
			return mcp.NewToolResultErrorf("get bookings: %v", err), nil
		}
		if len(bookings) == 0 {
			return mcp.NewToolResultText("No bookings found."), nil
		}

		var active, history []aptus.Booking
		for _, b := range bookings {
			if b.IsHistory {
				history = append(history, b)
			} else {
				active = append(active, b)
			}
		}

		var sb strings.Builder
		if len(active) > 0 {
			sb.WriteString("Active bookings:\n")
			for _, b := range active {
				fmt.Fprintf(&sb, "  • [ID: %d] %s  %s  %s", b.BookingID, b.TimeSlot, b.DateStr, b.Group)
				if b.Location != "" {
					sb.WriteString("  " + b.Location)
				}
				sb.WriteString("\n")
			}
		} else {
			sb.WriteString("No active bookings.\n")
		}

		if len(history) > 0 {
			fmt.Fprintf(&sb, "\nRecent history (%d):\n", len(history))
			for _, b := range history {
				fmt.Fprintf(&sb, "  • %s  %s  %s", b.TimeSlot, b.DateStr, b.Group)
				if b.Location != "" {
					sb.WriteString("  " + b.Location)
				}
				sb.WriteString("\n")
			}
		}
		return mcp.NewToolResultText(sb.String()), nil
	}
}

func getFirstAvailableHandler(client aptus.API) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		count := req.GetInt("count", 10)
		if count > 50 {
			count = 50
		}
		if count < 1 {
			count = 1
		}

		slots, err := client.GetFirstAvailable(ctx, count)
		if err != nil {
			return mcp.NewToolResultErrorf("get first available: %v", err), nil
		}
		if len(slots) == 0 {
			return mcp.NewToolResultText("No available slots found."), nil
		}

		var sb strings.Builder
		fmt.Fprintf(&sb, "First %d available slots:\n", len(slots))
		for i, s := range slots {
			fmt.Fprintf(&sb, "  %d. %s  %s  %s", i+1, s.TimeSlot, s.DateStr, s.Group)
			if s.Location != "" {
				sb.WriteString("  " + s.Location)
			}
			fmt.Fprintf(&sb, "  [pass_no=%d pass_date=%s group_id=%d]\n", s.PassNo, s.PassDate, s.BookingGroupID)
		}
		return mcp.NewToolResultText(sb.String()), nil
	}
}

func getBookingGroupsHandler(client aptus.API) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		groups, err := client.GetBookingGroups(ctx)
		if err != nil {
			return mcp.NewToolResultErrorf("get groups: %v", err), nil
		}
		if len(groups) == 0 {
			return mcp.NewToolResultText("No booking groups found."), nil
		}

		var sb strings.Builder
		sb.WriteString("Available laundry rooms:\n")
		for _, g := range groups {
			fmt.Fprintf(&sb, "  • [ID: %d] %s\n", g.ID, g.Name)
		}
		return mcp.NewToolResultText(sb.String()), nil
	}
}

func getWeekCalendarHandler(client aptus.API) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		groupID, err := req.RequireInt("booking_group_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		passDate := req.GetString("pass_date", "")

		days, err := client.GetWeekCalendar(ctx, groupID, passDate)
		if err != nil {
			return mcp.NewToolResultErrorf("get calendar: %v", err), nil
		}
		if len(days) == 0 {
			return mcp.NewToolResultText("No calendar data found."), nil
		}

		var sb strings.Builder
		fmt.Fprintf(&sb, "Weekly calendar for group %d:\n\n", groupID)
		for _, day := range days {
			fmt.Fprintf(&sb, "%s %s:\n", day.Weekday, day.DayNum)
			for _, iv := range day.Intervals {
				marker := "  "
				switch iv.Status {
				case aptus.StatusFree:
					marker = "🟢"
				case aptus.StatusBooked:
					marker = "🔵"
				case aptus.StatusUnavailable:
					marker = "⚫"
				}
				fmt.Fprintf(&sb, "  %s %-14s", marker, iv.TimeSlot)
				switch iv.Status {
				case aptus.StatusFree:
					if passNo, pd, gID, ok := iv.BookParams(); ok {
						fmt.Fprintf(&sb, "  [FREE: pass_no=%d pass_date=%s group_id=%d]", passNo, pd, gID)
					} else {
						sb.WriteString("  [FREE]")
					}
				case aptus.StatusBooked:
					fmt.Fprintf(&sb, "  [YOUR BOOKING: id=%s]", iv.BookingID)
				case aptus.StatusUnavailable:
					sb.WriteString("  [UNAVAILABLE]")
				}
				sb.WriteString("\n")
			}
			sb.WriteString("\n")
		}
		sb.WriteString("Legend: 🟢 Free  🔵 Your booking  ⚫ Unavailable\n")
		sb.WriteString("To book a free slot: book_slot with the pass_no/pass_date/group_id shown.\n")
		sb.WriteString("To monitor an unavailable slot: add_watch with its group, date, and time.\n")

		return mcp.NewToolResultText(sb.String()), nil
	}
}

func getWatchesHandler(store state.Store) server.ToolHandlerFunc {
	return func(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		watches, err := store.LoadWatches()
		if err != nil {
			return mcp.NewToolResultErrorf("load watches: %v", err), nil
		}
		if len(watches) == 0 {
			return mcp.NewToolResultText("No active watches."), nil
		}
		var out strings.Builder
		fmt.Fprintf(&out, "Active watches (%d):\n", len(watches))
		for i, w := range watches {
			fmt.Fprintf(&out, "  %d. %s  %s  %s  [group_id=%d]\n",
				i, watch.FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName, w.GroupID)
		}
		return mcp.NewToolResultText(out.String()), nil
	}
}

func addWatchHandler(store state.Store) server.ToolHandlerFunc {
	return func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		groupID, err := req.RequireInt("group_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		groupName, err := req.RequireString("group_name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		dateText, err := req.RequireString("target_date")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		timeSlot, err := req.RequireString("time_slot")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		targetDate, err := time.ParseInLocation("2006-01-02", dateText, time.Local)
		if err != nil {
			return mcp.NewToolResultErrorf("invalid target_date: %v", err), nil
		}

		candidate := watch.Watch{
			GroupID: groupID, GroupName: groupName,
			TargetDate: targetDate, TimeSlot: timeSlot,
		}
		watches, err := store.LoadWatches()
		if err != nil {
			return mcp.NewToolResultErrorf("load watches: %v", err), nil
		}
		for _, existing := range watches {
			if existing.Equal(candidate) {
				return mcp.NewToolResultError("A watch for this slot already exists."), nil
			}
		}
		watches = append(watches, candidate)
		watch.Sort(watches)
		if err := store.SaveWatches(watches); err != nil {
			return mcp.NewToolResultErrorf("save watches: %v", err), nil
		}
		return mcp.NewToolResultText("Watch added: " + candidate.Desc()), nil
	}
}

func removeWatchHandler(store state.Store) server.ToolHandlerFunc {
	return func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		index, err := req.RequireInt("index")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		watches, err := store.LoadWatches()
		if err != nil {
			return mcp.NewToolResultErrorf("load watches: %v", err), nil
		}
		if index < 0 || index >= len(watches) {
			return mcp.NewToolResultErrorf("invalid watch index %d (have %d watches)", index, len(watches)), nil
		}
		removed := watches[index]
		watches = append(watches[:index], watches[index+1:]...)
		if err := store.SaveWatches(watches); err != nil {
			return mcp.NewToolResultErrorf("save watches: %v", err), nil
		}
		return mcp.NewToolResultText("Removed watch: " + removed.Desc()), nil
	}
}

func bookSlotHandler(client aptus.API) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		passNo, err := req.RequireInt("pass_no")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		passDate, err := req.RequireString("pass_date")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		groupID, err := req.RequireInt("booking_group_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		if err := client.BookSlot(ctx, passNo, passDate, groupID); err != nil {
			return mcp.NewToolResultErrorf("booking failed: %v", err), nil
		}
		return mcp.NewToolResultText(fmt.Sprintf(
			"Successfully booked slot (pass_no=%d, date=%s, group=%d).", passNo, passDate, groupID)), nil
	}
}

func unbookSlotHandler(client aptus.API) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		bookingID, err := req.RequireInt("booking_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := client.Unbook(ctx, bookingID); err != nil {
			return mcp.NewToolResultErrorf("unbooking failed: %v", err), nil
		}
		return mcp.NewToolResultText(fmt.Sprintf("Successfully cancelled booking %d.", bookingID)), nil
	}
}
