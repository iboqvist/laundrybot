package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendPostsMessage(t *testing.T) {
	var gotPath, gotChat, gotText string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotChat = r.FormValue("chat_id")
		gotText = r.FormValue("text")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := Telegram{Token: "123:abc", ChatID: "42", BaseURL: srv.URL}
	if err := tg.Send(context.Background(), "Tvätt & tork — bokad"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if gotPath != "/bot123:abc/sendMessage" {
		t.Errorf("path = %q", gotPath)
	}
	if gotChat != "42" || gotText != "Tvätt & tork — bokad" {
		t.Errorf("chat_id = %q, text = %q", gotChat, gotText)
	}
}

func TestSendDisabledIsNoop(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	for _, tg := range []Telegram{
		{BaseURL: srv.URL},
		{Token: "t", BaseURL: srv.URL},
		{ChatID: "c", BaseURL: srv.URL},
	} {
		if err := tg.Send(context.Background(), "hi"); err != nil {
			t.Errorf("Send(%+v): %v", tg, err)
		}
	}
	if called {
		t.Error("disabled notifier made a request")
	}
}

func TestSendReportsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer srv.Close()

	err := Telegram{Token: "t", ChatID: "c", BaseURL: srv.URL}.Send(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("err = %v, want chat not found", err)
	}
}

func TestSendRedactsTokenFromTransportErrors(t *testing.T) {
	srv := httptest.NewServer(nil)
	srv.Close() // connection refused

	err := Telegram{Token: "secret-token", ChatID: "c", BaseURL: srv.URL}.Send(context.Background(), "hi")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Errorf("error leaks token: %v", err)
	}
}
