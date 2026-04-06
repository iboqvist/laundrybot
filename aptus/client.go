package aptus

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36"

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

type Interval struct {
	TimeSlot  string
	Status    string // "free", "booked", "unavailable"
	BookURL   string
	BookingID string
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

type Client struct {
	baseURL  string
	username string
	password string
	http     *http.Client
	loggedIn bool
}

// HTTPClient returns the underlying http.Client (for debugging).
func (c *Client) HTTPClient() *http.Client { return c.http }

func NewClient(baseURL, username, password string) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{
		baseURL:  baseURL,
		username: username,
		password: password,
		http: &http.Client{
			Jar:     jar,
			Timeout: 30 * time.Second,
		},
	}
}

// do executes an HTTP request with browser headers. Does NOT follow redirects.
func (c *Client) do(method, rawURL string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	// Temporarily disable redirect following
	orig := c.http.CheckRedirect
	c.http.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	defer func() { c.http.CheckRedirect = orig }()

	return c.http.Do(req)
}

// doFollow executes a GET with browser headers, following redirects.
func (c *Client) doFollow(rawURL string) (*http.Response, error) {
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	return c.http.Do(req)
}

func (c *Client) Login() error {
	// Step 1: Follow redirect chain to reach login form
	// GET /Account/Login → 302 → / → 302 → /Account/Login?ReturnUrl=...
	u := c.baseURL + "/Account/Login"
	var resp *http.Response
	var err error

	for range 10 {
		resp, err = c.do("GET", u, nil)
		if err != nil {
			return fmt.Errorf("get login: %w", err)
		}
		if resp.StatusCode != 302 {
			break
		}
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if !strings.HasPrefix(loc, "http") {
			loc = "https://portal.example.com" + loc
		}
		u = loc
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("unexpected status %d at %s", resp.StatusCode, u)
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return fmt.Errorf("parse login page: %w", err)
	}

	token, exists := doc.Find("input[name=__RequestVerificationToken]").Attr("value")
	if !exists {
		return fmt.Errorf("CSRF token not found")
	}

	saltStr, exists := doc.Find("input#PasswordSalt").Attr("value")
	if !exists {
		return fmt.Errorf("password salt not found")
	}
	salt, err := strconv.Atoi(saltStr)
	if err != nil {
		return fmt.Errorf("parse salt: %w", err)
	}

	// XOR-encode password
	var pwEnc strings.Builder
	for _, ch := range c.password {
		pwEnc.WriteRune(rune(int(ch) ^ salt))
	}

	// Step 2: POST login
	formData := url.Values{
		"DeviceType":                 {"PC"},
		"DesktopSelected":           {"true"},
		"__RequestVerificationToken": {token},
		"UserName":                   {c.username},
		"Password":                   {c.password},
		"PwEnc":                      {pwEnc.String()},
		"PasswordSalt":              {saltStr},
	}

	postResp, err := c.do("POST", u, strings.NewReader(formData.Encode()))
	if err != nil {
		return fmt.Errorf("post login: %w", err)
	}
	postResp.Body.Close()

	if postResp.StatusCode != 302 {
		return fmt.Errorf("login failed (status %d)", postResp.StatusCode)
	}

	c.loggedIn = true
	return nil
}

func (c *Client) ensureLogin() error {
	if !c.loggedIn {
		return c.Login()
	}
	return nil
}

func (c *Client) getDoc(path string) (*goquery.Document, error) {
	if err := c.ensureLogin(); err != nil {
		return nil, err
	}
	resp, err := c.doFollow(c.baseURL + path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return goquery.NewDocumentFromReader(resp.Body)
}

func (c *Client) GetMyBookings() ([]Booking, error) {
	doc, err := c.getDoc("/CustomerBooking")
	if err != nil {
		return nil, err
	}

	var bookings []Booking
	unbookRe := regexp.MustCompile(`Unbook/(\d+)`)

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
			TimeSlot:  strings.TrimSpace(divs.Eq(0).Text()),
			DateStr:   strings.TrimSpace(divs.Eq(1).Text()),
			Group:     strings.TrimSpace(divs.Eq(3).Text()),
			IsHistory: isHistory,
		}
		if divs.Length() > 4 {
			b.Location = strings.TrimSpace(divs.Eq(4).Text())
		}

		unbookBtn := card.Find("button.unbookButton")
		if unbookBtn.Length() > 0 {
			idStr, _ := unbookBtn.Attr("id")
			b.BookingID, _ = strconv.Atoi(idStr)
		}
		if b.BookingID == 0 {
			card.Find("script").Each(func(_ int, s *goquery.Selection) {
				if m := unbookRe.FindStringSubmatch(s.Text()); len(m) > 1 {
					b.BookingID, _ = strconv.Atoi(m[1])
				}
			})
		}

		bookings = append(bookings, b)
	})

	return bookings, nil
}

func (c *Client) GetFirstAvailable(count int) ([]AvailableSlot, error) {
	doc, err := c.getDoc(fmt.Sprintf("/CustomerBooking/FirstAvailable?categoryId=35&firstX=%d", count))
	if err != nil {
		return nil, err
	}

	bookRe := regexp.MustCompile(`passNo=(\d+)&passDate=([\d-]+)&bookingGroupId=(\d+)`)
	var slots []AvailableSlot

	doc.Find(".bookingCard").Each(func(_ int, card *goquery.Selection) {
		divs := card.ChildrenFiltered("div")
		if divs.Length() < 4 {
			return
		}

		s := AvailableSlot{
			TimeSlot: strings.TrimSpace(divs.Eq(0).Text()),
			DateStr:  strings.TrimSpace(divs.Eq(1).Text()),
		}

		divs.Each(func(_ int, d *goquery.Selection) {
			text := strings.TrimSpace(d.Text())
			if strings.HasPrefix(text, "Grupp") {
				s.Group = text
			}
			if strings.Contains(text, "Tvättstuga") || strings.Contains(strings.ToLower(text), "tvätt") {
				s.Location = text
			}
		})

		btn := card.Find("button.bookButton")
		if btn.Length() > 0 {
			onclick, _ := btn.Attr("onclick")
			if m := bookRe.FindStringSubmatch(onclick); len(m) > 3 {
				s.PassNo, _ = strconv.Atoi(m[1])
				s.PassDate = m[2]
				s.BookingGroupID, _ = strconv.Atoi(m[3])
			}
		}

		slots = append(slots, s)
	})

	return slots, nil
}

func (c *Client) GetWeekCalendar(bookingGroupID int, passDate string) ([]DaySlots, error) {
	path := fmt.Sprintf("/CustomerBooking/BookingCalendar?bookingGroupId=%d", bookingGroupID)
	if passDate != "" {
		path += "&passDate=" + passDate
	}

	doc, err := c.getDoc(path)
	if err != nil {
		return nil, err
	}

	bookURLRe := regexp.MustCompile(`'([^']*Book\?[^']*)'`)
	timeRe := regexp.MustCompile(`(\d{2}:\d{2}\s*-\s*\d{2}:\d{2})`)
	var days []DaySlots

	doc.Find(".dayColumn").Each(func(_ int, col *goquery.Selection) {
		weekday := strings.TrimSpace(col.Find(".weekDay").First().Text())
		dayNum := strings.TrimSpace(col.Find(".dayOfMonth").First().Text())
		if weekday == "" || dayNum == "" {
			return
		}

		day := DaySlots{Weekday: weekday, DayNum: dayNum}

		col.Find(".interval").Each(func(_ int, interval *goquery.Selection) {
			classes, _ := interval.Attr("class")
			timeText := strings.TrimSpace(interval.Find("div").First().Text())
			timeMatch := timeRe.FindString(timeText)
			if timeMatch == "" {
				timeMatch = timeText
			}

			iv := Interval{TimeSlot: timeMatch}

			if strings.Contains(classes, "bookable") && interval.Find("button.bookButton").Length() > 0 {
				iv.Status = "free"
				onclick, _ := interval.Find("button.bookButton").Attr("onclick")
				if m := bookURLRe.FindStringSubmatch(onclick); len(m) > 1 {
					iv.BookURL = m[1]
				}
			} else if interval.Find("button.unbookButton").Length() > 0 {
				iv.Status = "booked"
				iv.BookingID, _ = interval.Find("button.unbookButton").Attr("id")
			} else {
				iv.Status = "unavailable"
			}

			day.Intervals = append(day.Intervals, iv)
		})

		days = append(days, day)
	})

	return days, nil
}

func (c *Client) GetBookingGroups() ([]BookingGroup, error) {
	// Discover groups dynamically from FirstAvailable page
	slots, err := c.GetFirstAvailable(30)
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

func (c *Client) BookSlot(passNo int, passDate string, bookingGroupID int) error {
	if err := c.ensureLogin(); err != nil {
		return err
	}
	u := fmt.Sprintf("%s/CustomerBooking/Book?passNo=%d&passDate=%s&bookingGroupId=%d",
		c.baseURL, passNo, passDate, bookingGroupID)
	resp, err := c.doFollow(u)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Client) BookFirstAvailable(passNo int, passDate string, bookingGroupID int) error {
	if err := c.ensureLogin(); err != nil {
		return err
	}
	u := fmt.Sprintf("%s/CustomerBooking/BookFirstAvailable?passNo=%d&passDate=%s&bookingGroupId=%d",
		c.baseURL, passNo, passDate, bookingGroupID)
	resp, err := c.doFollow(u)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Client) Unbook(bookingID int) error {
	if err := c.ensureLogin(); err != nil {
		return err
	}
	u := fmt.Sprintf("%s/CustomerBooking/Unbook/%d", c.baseURL, bookingID)
	resp, err := c.doFollow(u)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
