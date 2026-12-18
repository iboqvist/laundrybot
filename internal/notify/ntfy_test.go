package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNtfySendPublishesMessage(t *testing.T) {
	var gotPath, gotAuth, gotBody, gotTitle, gotPriority, gotTags string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotTitle = r.Header.Get("Title")
		gotPriority = r.Header.Get("Priority")
		gotTags = r.Header.Get("Tags")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
	}))
	defer srv.Close()

	n := Ntfy{URL: srv.URL + "/", Topic: "laundry", Token: "tk_secret"}
	if err := n.Send(context.Background(), "Tvätt & tork — bokad"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if gotPath != "/laundry" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer tk_secret" {
		t.Errorf("authorization = %q", gotAuth)
	}
	if gotBody != "Tvätt & tork — bokad" {
		t.Errorf("body = %q", gotBody)
	}
	if gotTitle != "laundrybot" || gotPriority != "4" || gotTags != "calendar" {
		t.Errorf("headers: title=%q priority=%q tags=%q", gotTitle, gotPriority, gotTags)
	}
}

func TestNtfySendDisabledIsNoop(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	for _, n := range []Ntfy{
		{URL: srv.URL},
		{Topic: "laundry"},
		{URL: srv.URL, Topic: ""},
	} {
		if err := n.Send(context.Background(), "hi"); err != nil {
			t.Errorf("Send(%+v): %v", n, err)
		}
	}
	if called {
		t.Error("disabled notifier made a request")
	}
}

func TestNtfySendReportsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("forbidden"))
	}))
	defer srv.Close()

	err := Ntfy{URL: srv.URL, Topic: "laundry"}.Send(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v", err)
	}
}

func TestNtfySendRedactsToken(t *testing.T) {
	n := Ntfy{URL: "http://127.0.0.1:1", Topic: "laundry", Token: "tk_secret"}
	err := n.Send(context.Background(), "hi")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "tk_secret") {
		t.Fatalf("token leaked in error: %v", err)
	}
}

type stubNotifier struct {
	enabled bool
	err     error
	sent    []string
}

func (s *stubNotifier) Enabled() bool { return s.enabled }
func (s *stubNotifier) Send(_ context.Context, text string) error {
	s.sent = append(s.sent, text)
	return s.err
}

func TestMultiFansOutAndJoinsErrors(t *testing.T) {
	disabled := &stubNotifier{}
	ok := &stubNotifier{enabled: true}
	bad := &stubNotifier{enabled: true, err: errors.New("boom")}
	m := Multi{nil, disabled, ok, bad}

	if !m.Enabled() {
		t.Fatal("Multi.Enabled = false with enabled children")
	}
	err := m.Send(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if len(disabled.sent) != 0 {
		t.Error("disabled notifier was sent to")
	}
	if len(ok.sent) != 1 || ok.sent[0] != "hi" {
		t.Errorf("ok.sent = %v", ok.sent)
	}
	if len(bad.sent) != 1 {
		t.Errorf("bad.sent = %v", bad.sent)
	}
	if (Multi{disabled, nil}).Enabled() {
		t.Error("Multi.Enabled = true with only disabled children")
	}
}
