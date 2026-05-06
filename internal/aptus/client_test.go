package aptus

import "testing"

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

func TestCountBookings(t *testing.T) {
	bs := []Booking{
		{Group: "Grupp 1", Location: "Tvättstuga A", IsHistory: false},
		{Group: "Grupp 2", Location: "Tvättstuga A", IsHistory: false},
		{Group: "Grupp 1", Location: "Tvättstuga A", IsHistory: true}, // history shouldn't count
		{Group: "Grupp 1", Location: "Tvättstuga B", IsHistory: false},
	}

	total, inGroup := countBookings(bs, "Tvättstuga A - Grupp 1")
	if total != 3 {
		t.Errorf("total = %d, want 3", total)
	}
	if inGroup != 1 {
		t.Errorf("inGroup = %d, want 1", inGroup)
	}

	total, inGroup = countBookings(bs, "")
	if total != 3 || inGroup != 0 {
		t.Errorf("total/inGroup = %d/%d, want 3/0", total, inGroup)
	}
}
