// Package aptus is an HTTP client for Aptus laundry-booking portals.
//
// The portal renders server-side HTML and uses XOR-obfuscated form posts for
// login. This client mimics a browser session: it parses HTML with goquery,
// holds a cookie jar for the session, and follows the same multi-redirect
// login flow a browser would.
package aptus

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36"
	defaultTimeout   = 30 * time.Second

	// laundryCategoryID is the Aptus categoryId for laundry rooms.
	laundryCategoryID = 35

	// MaxActiveBookings is the concurrent-bookings-per-user limit enforced by
	// the portal (verified empirically against a live deployment, 2026-07: a
	// third booking is silently rejected even across distinct groups). Other
	// deployments may differ; the server-side verification in BookSlot is the
	// real backstop, this constant just produces a clearer error sooner.
	MaxActiveBookings = 2
)

var (
	bookURLRe     = regexp.MustCompile(`passNo=(\d+)&passDate=([\d-]+)&bookingGroupId=(\d+)`)
	timeRe        = regexp.MustCompile(`(\d{2}:\d{2}\s*-\s*\d{2}:\d{2})`)
	unbookRe      = regexp.MustCompile(`Unbook/(\d+)`)
	onclickBookRe = regexp.MustCompile(`'([^']*Book\?[^']*)'`)
)

type Booking struct {
	BookingID int
	TimeSlot  string
	DateStr   string
	Group     string
	Location  string
	IsHistory bool
}

type AvailableSlot struct {
	TimeSlot       string
	DateStr        string
	Group          string
	Location       string
	PassNo         int
	PassDate       string
	BookingGroupID int
}

type IntervalStatus string

const (
	StatusFree        IntervalStatus = "free"
	StatusBooked      IntervalStatus = "booked"
	StatusUnavailable IntervalStatus = "unavailable"
)

type Interval struct {
	TimeSlot  string
	Status    IntervalStatus
	BookURL   string
	BookingID string
}

// BookParams parses booking parameters from BookURL. ok is false for empty
// or unparseable URLs.
func (iv Interval) BookParams() (passNo int, passDate string, groupID int, ok bool) {
	if iv.BookURL == "" {
		return 0, "", 0, false
	}
	m := bookURLRe.FindStringSubmatch(iv.BookURL)
	if len(m) <= 3 {
		return 0, "", 0, false
	}
	passNo, _ = strconv.Atoi(m[1])
	passDate = m[2]
	groupID, _ = strconv.Atoi(m[3])
	return passNo, passDate, groupID, true
}

type DaySlots struct {
	Weekday   string
	DayNum    string
	Intervals []Interval
}

type BookingGroup struct {
	ID   int
	Name string
}

// API is the portal-facing surface the rest of laundrybot consumes. Both
// *Client (direct portal access) and the remote client (a laundrybot server
// instance, see internal/remote) implement it, so the TUI and MCP server can
// run as thin clients against a server instead.
type API interface {
	Login(ctx context.Context) error
	GetMyBookings(ctx context.Context) ([]Booking, error)
	GetFirstAvailable(ctx context.Context, count int) ([]AvailableSlot, error)
	GetBookingGroups(ctx context.Context) ([]BookingGroup, error)
	GetWeekCalendar(ctx context.Context, bookingGroupID int, passDate string) ([]DaySlots, error)
	BookSlot(ctx context.Context, passNo int, passDate string, bookingGroupID int) error
	Unbook(ctx context.Context, bookingID int) error
}

var _ API = (*Client)(nil)

// Client is a session-bound API wrapper. It is safe for concurrent use.
type Client struct {
	baseURL  string
	username string
	password string

	// Two clients sharing one cookie jar: one follows redirects (the default
	// for normal calls), one doesn't (used by login, which must inspect 302s).
	follow   *http.Client
	noFollow *http.Client

	mu       sync.Mutex
	loggedIn bool
}

func NewClient(baseURL, username, password string) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		username: username,
		password: password,
		follow:   &http.Client{Jar: jar, Timeout: defaultTimeout},
		noFollow: &http.Client{
			Jar:     jar,
			Timeout: defaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// clean trims portal-scraped text and strips control characters (including
// ANSI/OSC escape sequences) so untrusted portal content can never inject
// terminal control sequences when displayed by the TUI.
func clean(s string) string {
	s = strings.TrimSpace(s)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}

func (c *Client) newRequest(ctx context.Context, method, rawURL string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req, nil
}

// Login authenticates and stores session cookies. Subsequent calls are no-ops
// while the session is alive.
func (c *Client) Login(ctx context.Context) error {
	c.mu.Lock()
	if c.loggedIn {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	// Step 1: chase the redirect chain to the login form.
	// GET /Account/Login → 302 → / → 302 → /Account/Login?ReturnUrl=...
	loginURL, err := url.Parse(c.baseURL + "/Account/Login")
	if err != nil {
		return fmt.Errorf("parse base URL: %w", err)
	}

	current := loginURL.String()
	var resp *http.Response
	for i := 0; i < 10; i++ {
		req, err := c.newRequest(ctx, http.MethodGet, current, nil)
		if err != nil {
			return err
		}
		resp, err = c.noFollow.Do(req)
		if err != nil {
			return fmt.Errorf("get login: %w", err)
		}
		if resp.StatusCode != http.StatusFound {
			break
		}
		resp.Body.Close()
		loc, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			return fmt.Errorf("parse redirect: %w", err)
		}
		current = loginURL.ResolveReference(loc).String()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d at %s", resp.StatusCode, current)
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return fmt.Errorf("parse login page: %w", err)
	}

	token, ok := doc.Find("input[name=__RequestVerificationToken]").Attr("value")
	if !ok {
		return fmt.Errorf("CSRF token not found on login page")
	}

	saltStr, ok := doc.Find("input#PasswordSalt").Attr("value")
	if !ok {
		return fmt.Errorf("password salt not found on login page")
	}
	salt, err := strconv.Atoi(saltStr)
	if err != nil {
		return fmt.Errorf("parse password salt: %w", err)
	}

	var pwEnc strings.Builder
	for _, ch := range c.password {
		pwEnc.WriteRune(rune(int(ch) ^ salt))
	}

	form := url.Values{
		"DeviceType":                 {"PC"},
		"DesktopSelected":            {"true"},
		"__RequestVerificationToken": {token},
		"UserName":                   {c.username},
		"Password":                   {c.password},
		"PwEnc":                      {pwEnc.String()},
		"PasswordSalt":               {saltStr},
	}

	req, err := c.newRequest(ctx, http.MethodPost, current, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	postResp, err := c.noFollow.Do(req)
	if err != nil {
		return fmt.Errorf("post login: %w", err)
	}
	postResp.Body.Close()

	if postResp.StatusCode != http.StatusFound {
		return fmt.Errorf("login failed (status %d) — wrong username or password?", postResp.StatusCode)
	}

	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	return nil
}

// getAuthed performs an authenticated GET. Sessions expire server-side after
// idle periods; the portal then answers any page with a redirect to the login
// page (which `follow` silently turns into a 200 of login-page HTML). Detect
// that, re-authenticate once, and retry — otherwise scrapers would parse the
// login page and quietly return empty results forever.
func (c *Client) getAuthed(ctx context.Context, rawURL string) (*http.Response, error) {
	if err := c.Login(ctx); err != nil {
		return nil, err
	}
	for attempt := 0; ; attempt++ {
		req, err := c.newRequest(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.follow.Do(req)
		if err != nil {
			return nil, err
		}
		if !landedOnLoginPage(resp) {
			return resp, nil
		}
		resp.Body.Close()
		if attempt > 0 {
			return nil, fmt.Errorf("session expired: still redirected to login after re-authenticating")
		}
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if err := c.Login(ctx); err != nil {
			return nil, fmt.Errorf("session expired, re-login failed: %w", err)
		}
	}
}

// landedOnLoginPage reports whether a redirect-followed response ended up on
// the login page instead of the requested one. resp.Request is the final
// request in the redirect chain.
func landedOnLoginPage(resp *http.Response) bool {
	return resp.Request != nil && strings.Contains(resp.Request.URL.Path, "/Account/Login")
}

func (c *Client) getDoc(ctx context.Context, path string) (*goquery.Document, error) {
	resp, err := c.getAuthed(ctx, c.baseURL+path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return goquery.NewDocumentFromReader(resp.Body)
}

func (c *Client) GetMyBookings(ctx context.Context) ([]Booking, error) {
	doc, err := c.getDoc(ctx, "/CustomerBooking")
	if err != nil {
		return nil, err
	}

	var bookings []Booking
	doc.Find(".bookingCard").Each(func(_ int, card *goquery.Selection) {
		if id, _ := card.Attr("id"); id == "newBookingCard" {
			return
		}

		isHistory := false
		if _, exists := card.Attr("data-disabled"); exists {
			isHistory = true
		}
		if !isHistory && card.Find("button.unbookButton").Length() == 0 {
			isHistory = true
		}

		divs := card.ChildrenFiltered("div")
		if divs.Length() < 4 {
			return
		}

		b := Booking{
			TimeSlot:  clean(divs.Eq(0).Text()),
			DateStr:   clean(divs.Eq(1).Text()),
			Group:     clean(divs.Eq(3).Text()),
			IsHistory: isHistory,
		}
		if divs.Length() > 4 {
			b.Location = clean(divs.Eq(4).Text())
		}

		if btn := card.Find("button.unbookButton"); btn.Length() > 0 {
			idStr, _ := btn.Attr("id")
			b.BookingID, _ = strconv.Atoi(idStr)
		}
		if b.BookingID == 0 {
			card.Find("script").EachWithBreak(func(_ int, s *goquery.Selection) bool {
				if m := unbookRe.FindStringSubmatch(s.Text()); len(m) > 1 {
					b.BookingID, _ = strconv.Atoi(m[1])
					return false
				}
				return true
			})
		}

		bookings = append(bookings, b)
	})

	return bookings, nil
}

func (c *Client) GetFirstAvailable(ctx context.Context, count int) ([]AvailableSlot, error) {
	path := fmt.Sprintf("/CustomerBooking/FirstAvailable?categoryId=%d&firstX=%d", laundryCategoryID, count)
	doc, err := c.getDoc(ctx, path)
	if err != nil {
		return nil, err
	}

	var slots []AvailableSlot
	doc.Find(".bookingCard").Each(func(_ int, card *goquery.Selection) {
		divs := card.ChildrenFiltered("div")
		if divs.Length() < 4 {
			return
		}

		s := AvailableSlot{
			TimeSlot: clean(divs.Eq(0).Text()),
			DateStr:  clean(divs.Eq(1).Text()),
		}

		divs.Each(func(_ int, d *goquery.Selection) {
			text := clean(d.Text())
			switch {
			case strings.HasPrefix(text, "Grupp"):
				s.Group = text
			case strings.Contains(strings.ToLower(text), "tvätt"):
				s.Location = text
			}
		})

		if btn := card.Find("button.bookButton"); btn.Length() > 0 {
			onclick, _ := btn.Attr("onclick")
			if m := bookURLRe.FindStringSubmatch(onclick); len(m) > 3 {
				s.PassNo, _ = strconv.Atoi(m[1])
				s.PassDate = m[2]
				s.BookingGroupID, _ = strconv.Atoi(m[3])
			}
		}

		slots = append(slots, s)
	})

	return slots, nil
}

func (c *Client) GetWeekCalendar(ctx context.Context, bookingGroupID int, passDate string) ([]DaySlots, error) {
	q := url.Values{"bookingGroupId": {strconv.Itoa(bookingGroupID)}}
	if passDate != "" {
		q.Set("passDate", passDate)
	}
	path := "/CustomerBooking/BookingCalendar?" + q.Encode()

	doc, err := c.getDoc(ctx, path)
	if err != nil {
		return nil, err
	}

	var days []DaySlots
	doc.Find(".dayColumn").Each(func(_ int, col *goquery.Selection) {
		weekday := clean(col.Find(".weekDay").First().Text())
		dayNum := clean(col.Find(".dayOfMonth").First().Text())
		if weekday == "" || dayNum == "" {
			return
		}

		day := DaySlots{Weekday: weekday, DayNum: dayNum}
		col.Find(".interval").Each(func(_ int, interval *goquery.Selection) {
			classes, _ := interval.Attr("class")
			timeText := clean(interval.Find("div").First().Text())
			timeMatch := timeRe.FindString(timeText)
			if timeMatch == "" {
				timeMatch = timeText
			}

			iv := Interval{TimeSlot: timeMatch}
			switch {
			case strings.Contains(classes, "bookable") && interval.Find("button.bookButton").Length() > 0:
				iv.Status = StatusFree
				onclick, _ := interval.Find("button.bookButton").Attr("onclick")
				if m := onclickBookRe.FindStringSubmatch(onclick); len(m) > 1 {
					iv.BookURL = m[1]
				}
			case interval.Find("button.unbookButton").Length() > 0:
				iv.Status = StatusBooked
				iv.BookingID, _ = interval.Find("button.unbookButton").Attr("id")
			default:
				iv.Status = StatusUnavailable
			}
			day.Intervals = append(day.Intervals, iv)
		})
		days = append(days, day)
	})

	return days, nil
}

// GetBookingGroups discovers laundry rooms by scanning the FirstAvailable page.
// The portal has no dedicated endpoint for this.
func (c *Client) GetBookingGroups(ctx context.Context) ([]BookingGroup, error) {
	slots, err := c.GetFirstAvailable(ctx, 30)
	if err != nil {
		return nil, fmt.Errorf("fetch groups: %w", err)
	}

	seen := map[int]bool{}
	var groups []BookingGroup
	for _, s := range slots {
		if s.BookingGroupID == 0 || seen[s.BookingGroupID] {
			continue
		}
		seen[s.BookingGroupID] = true
		groups = append(groups, BookingGroup{
			ID:   s.BookingGroupID,
			Name: s.Location + " - " + s.Group,
		})
	}
	return groups, nil
}

func (c *Client) BookSlot(ctx context.Context, passNo int, passDate string, bookingGroupID int) error {
	if err := c.Login(ctx); err != nil {
		return err
	}

	beforeBookings, _ := c.GetMyBookings(ctx)
	totalBefore := CountUpcomingBookings(beforeBookings, time.Now())
	if totalBefore >= MaxActiveBookings {
		return fmt.Errorf("already at max %d upcoming bookings", MaxActiveBookings)
	}

	q := url.Values{
		"passNo":         {strconv.Itoa(passNo)},
		"passDate":       {passDate},
		"bookingGroupId": {strconv.Itoa(bookingGroupID)},
	}
	resp, err := c.getAuthed(ctx, c.baseURL+"/CustomerBooking/Book?"+q.Encode())
	if err != nil {
		return err
	}
	if err := checkBookingResponse(resp, "Book"); err != nil {
		return err
	}

	// The portal sometimes silently rejects bookings (no error page, but the
	// booking doesn't appear). Re-fetch and verify the count went up.
	afterBookings, _ := c.GetMyBookings(ctx)
	totalAfter := CountUpcomingBookings(afterBookings, time.Now())
	if totalAfter <= totalBefore {
		return fmt.Errorf("booking rejected by server (active bookings unchanged at %d)", totalAfter)
	}
	return nil
}

func (c *Client) Unbook(ctx context.Context, bookingID int) error {
	u := fmt.Sprintf("%s/CustomerBooking/Unbook/%d", c.baseURL, bookingID)
	resp, err := c.getAuthed(ctx, u)
	if err != nil {
		return err
	}
	return checkBookingResponse(resp, "Unbook")
}

// CountUpcomingBookings counts bookings that haven't started yet — the portal
// only counts those toward MaxActiveBookings, so an ongoing slot frees up
// capacity the moment it begins. Non-history bookings whose times can't be
// parsed are counted conservatively.
func CountUpcomingBookings(bookings []Booking, now time.Time) int {
	total := 0
	for _, b := range bookings {
		if b.IsHistory {
			continue
		}
		if start, _, ok := b.Times(now); !ok || start.After(now) {
			total++
		}
	}
	return total
}

func checkBookingResponse(resp *http.Response, action string) error {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s: read response: %w", action, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", action, resp.StatusCode)
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	if msg := clean(doc.Find(".validation-summary-errors li, .alert-danger").First().Text()); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	return nil
}
