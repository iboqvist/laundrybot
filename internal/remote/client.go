// Package remote implements the laundrybot client interfaces against a
// laundrybot server (laundrybot --serve) over HTTP. It lets the TUI and MCP
// server run as thin clients: the server owns the portal session, any
// outbound proxy (e.g. for geo-restricted portals), watches, and the
// auto-book schedule.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/iboqvist/laundrybot/internal/api"
	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"
)

// Client talks to a laundrybot server. It implements aptus.API and
// state.Store.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

var (
	_ aptus.API   = (*Client)(nil)
	_ state.Store = (*Client)(nil)
)

// New returns a client for the server at baseURL authenticating with token.
func New(baseURL, token string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Token: token}
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// do performs a JSON request. in is marshaled as the body when non-nil; out
// receives the decoded response when non-nil.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("server: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s", api.DecodeError(data, fmt.Sprintf("HTTP %d", resp.StatusCode)))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("server: decode response: %w", err)
	}
	return nil
}

// Login checks that the server is reachable and the token is accepted. The
// portal login itself happens server-side on demand.
func (c *Client) Login(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/api/ping", nil, nil, nil)
}

func (c *Client) GetMyBookings(ctx context.Context) ([]aptus.Booking, error) {
	var out []aptus.Booking
	err := c.do(ctx, http.MethodGet, "/api/bookings", nil, nil, &out)
	return out, err
}

func (c *Client) GetFirstAvailable(ctx context.Context, count int) ([]aptus.AvailableSlot, error) {
	var out []aptus.AvailableSlot
	q := url.Values{"count": {fmt.Sprint(count)}}
	err := c.do(ctx, http.MethodGet, "/api/slots", q, nil, &out)
	return out, err
}

func (c *Client) GetBookingGroups(ctx context.Context) ([]aptus.BookingGroup, error) {
	var out []aptus.BookingGroup
	err := c.do(ctx, http.MethodGet, "/api/groups", nil, nil, &out)
	return out, err
}

func (c *Client) GetWeekCalendar(ctx context.Context, bookingGroupID int, passDate string) ([]aptus.DaySlots, error) {
	var out []aptus.DaySlots
	q := url.Values{"group_id": {fmt.Sprint(bookingGroupID)}}
	if passDate != "" {
		q.Set("pass_date", passDate)
	}
	err := c.do(ctx, http.MethodGet, "/api/calendar", q, nil, &out)
	return out, err
}

func (c *Client) BookSlot(ctx context.Context, passNo int, passDate string, bookingGroupID int) error {
	body := map[string]any{"pass_no": passNo, "pass_date": passDate, "group_id": bookingGroupID}
	return c.do(ctx, http.MethodPost, "/api/book", nil, body, nil)
}

func (c *Client) Unbook(ctx context.Context, bookingID int) error {
	body := map[string]any{"booking_id": bookingID}
	return c.do(ctx, http.MethodPost, "/api/unbook", nil, body, nil)
}

func (c *Client) LoadWatches(ctx context.Context) ([]watch.Watch, error) {
	var out []watch.Watch
	if err := c.do(ctx, http.MethodGet, "/api/watches", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) AddWatch(ctx context.Context, w watch.Watch) ([]watch.Watch, error) {
	var out []watch.Watch
	if err := c.do(ctx, http.MethodPost, "/api/watches", nil, w, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) RemoveWatch(ctx context.Context, index int) ([]watch.Watch, error) {
	var out []watch.Watch
	q := url.Values{"index": {fmt.Sprint(index)}}
	if err := c.do(ctx, http.MethodDelete, "/api/watches", q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) RemoveWatches(ctx context.Context, toRemove []watch.Watch) ([]watch.Watch, error) {
	if toRemove == nil {
		toRemove = []watch.Watch{}
	}
	var out []watch.Watch
	if err := c.do(ctx, http.MethodPost, "/api/watches/remove", nil, toRemove, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) LoadSchedule(ctx context.Context) (schedule.Config, error) {
	out := schedule.Default()
	err := c.do(ctx, http.MethodGet, "/api/schedule", nil, nil, &out)
	return out, err
}

func (c *Client) SaveSchedule(ctx context.Context, cfg schedule.Config) error {
	return c.do(ctx, http.MethodPut, "/api/schedule", nil, cfg, nil)
}
