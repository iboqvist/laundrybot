package aptus

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIntervalBookParams(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantOK  bool
		wantPN  int
		wantPD  string
		wantGID int
	}{
		{
			name:   "well-formed",
			url:    "/CustomerBooking/Book?passNo=42&passDate=2026-05-06&bookingGroupId=10",
			wantOK: true, wantPN: 42, wantPD: "2026-05-06", wantGID: 10,
		},
		{
			name:   "extra params",
			url:    "Book?foo=bar&passNo=1&passDate=2026-05-06&bookingGroupId=2&baz=qux",
			wantOK: true, wantPN: 1, wantPD: "2026-05-06", wantGID: 2,
		},
		{
			name:   "empty",
			url:    "",
			wantOK: false,
		},
		{
			name:   "garbage",
			url:    "javascript:void(0)",
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			iv := Interval{BookURL: tt.url}
			pn, pd, gid, ok := iv.BookParams()
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if pn != tt.wantPN || pd != tt.wantPD || gid != tt.wantGID {
				t.Fatalf("got (%d, %q, %d), want (%d, %q, %d)",
					pn, pd, gid, tt.wantPN, tt.wantPD, tt.wantGID)
			}
		})
	}
}

// fakePortal simulates the Aptus portal's session behavior: pages redirect to
// the login page unless the request carries the current session cookie. Login
// issues a fresh cookie; ExpireSession invalidates all previously issued ones.
type fakePortal struct {
	mux     *http.ServeMux
	session int // current valid session; 0 = none issued yet
	logins  int
}

func newFakePortal() *fakePortal {
	p := &fakePortal{mux: http.NewServeMux()}

	p.mux.HandleFunc("/Account/Login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			p.logins++
			p.session++
			http.SetCookie(w, &http.Cookie{Name: "session", Value: fmt.Sprint(p.session), Path: "/"})
			w.Header().Set("Location", "/CustomerBooking")
			w.WriteHeader(http.StatusFound)
			return
		}
		fmt.Fprint(w, `<html><body><form>
			<input name="__RequestVerificationToken" value="tok"/>
			<input id="PasswordSalt" value="42"/>
		</form></body></html>`)
	})

	p.mux.HandleFunc("/CustomerBooking", func(w http.ResponseWriter, r *http.Request) {
		if !p.authed(r) {
			w.Header().Set("Location", "/Account/Login?ReturnUrl=%2FCustomerBooking")
			w.WriteHeader(http.StatusFound)
			return
		}
		fmt.Fprint(w, `<html><body>
			<div class="bookingCard">
				<div>07:00 - 10:00</div><div>MÅN 6 APR</div><div></div><div>Grupp 1</div><div>Tvättstuga A</div>
				<button class="unbookButton" id="123"></button>
			</div>
		</body></html>`)
	})

	return p
}

func (p *fakePortal) authed(r *http.Request) bool {
	c, err := r.Cookie("session")
	return err == nil && p.session > 0 && c.Value == fmt.Sprint(p.session)
}

// ExpireSession invalidates every cookie handed out so far, as an idle timeout
// on the server would.
func (p *fakePortal) ExpireSession() { p.session++ }

func TestReloginAfterSessionExpiry(t *testing.T) {
	portal := newFakePortal()
	srv := httptest.NewServer(portal.mux)
	defer srv.Close()

	client := NewClient(srv.URL, "user", "pass")
	ctx := context.Background()

	bookings, err := client.GetMyBookings(ctx)
	if err != nil {
		t.Fatalf("initial fetch: %v", err)
	}
	if len(bookings) != 1 {
		t.Fatalf("initial fetch: got %d bookings, want 1", len(bookings))
	}

	// Simulate the server dropping the session after an idle period.
	portal.ExpireSession()

	bookings, err = client.GetMyBookings(ctx)
	if err != nil {
		t.Fatalf("fetch after expiry: %v", err)
	}
	if len(bookings) != 1 {
		t.Fatalf("fetch after expiry: got %d bookings, want 1 — client parsed the login page instead of re-authenticating", len(bookings))
	}
	if portal.logins != 2 {
		t.Fatalf("expected 2 logins (initial + re-login), got %d", portal.logins)
	}
}

func TestCountUpcomingBookings(t *testing.T) {
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.Local) // Friday noon
	bs := []Booking{
		{DateStr: "LÖR 25 JUL", TimeSlot: "18:00 - 20:00"},                  // future: counts
		{DateStr: "FRE 24 JUL", TimeSlot: "10:00 - 13:00"},                  // ongoing: doesn't count
		{DateStr: "TOR 23 JUL", TimeSlot: "10:00 - 13:00", IsHistory: true}, // history: doesn't count
		{DateStr: "unparseable", TimeSlot: "?"},                             // unknown: counts conservatively
	}
	if got := CountUpcomingBookings(bs, now); got != 2 {
		t.Errorf("CountUpcomingBookings = %d, want 2", got)
	}
}

func TestBookingTimes(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	b := Booking{DateStr: "LÖR 2 JAN", TimeSlot: "22:00 - 01:00"}
	start, end, ok := b.Times(now)
	if !ok {
		t.Fatal("expected parseable booking")
	}
	if start.Year() != 2027 || start.Month() != time.January || start.Day() != 2 || start.Hour() != 22 {
		t.Fatalf("year inference across new year failed: %v", start)
	}
	if !end.After(start) || end.Day() != 3 {
		t.Fatalf("midnight-crossing end wrong: %v", end)
	}
}

func TestCleanStripsControlSequences(t *testing.T) {
	in := " Grupp 1\x1b]0;title\x07\x1b[2J\x9b31m "
	got := clean(in)
	for _, r := range got {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			t.Fatalf("clean left control char %q in %q", r, got)
		}
	}
	// Non-breaking space (used in portal time slots) must survive.
	if nbsp := clean("07:00\u00a0-\u00a010:00"); nbsp != "07:00\u00a0-\u00a010:00" {
		t.Errorf("clean mangled NBSP: %q", nbsp)
	}
}
