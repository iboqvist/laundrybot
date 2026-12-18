package notify

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Ntfy publishes messages to an ntfy topic. The zero value is disabled:
// Send is a no-op until both URL and Topic are set.
type Ntfy struct {
	URL   string // server base URL, e.g. https://ntfy.example.com or http://ntfy
	Topic string // topic to publish to
	Token string // optional bearer token for protected servers

	// HTTP overrides the client; nil means a client with a 15s timeout.
	HTTP *http.Client
}

// Enabled reports whether the server URL and topic are configured.
func (n Ntfy) Enabled() bool {
	return n.URL != "" && n.Topic != ""
}

// Send publishes text to the configured topic.
func (n Ntfy) Send(ctx context.Context, text string) error {
	if !n.Enabled() {
		return nil
	}
	client := n.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	endpoint := strings.TrimRight(n.URL, "/") + "/" + n.Topic
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(text))
	if err != nil {
		return redact(err, "ntfy", n.Token)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	// Booking events are time-sensitive: high priority (heads-up) with a
	// title and a calendar tag so they read well in the ntfy app.
	req.Header.Set("Title", "laundrybot")
	req.Header.Set("Priority", "4")
	req.Header.Set("Tags", "calendar")
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return redact(err, "ntfy", n.Token)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if msg := strings.TrimSpace(string(body)); msg != "" {
			return fmt.Errorf("ntfy: HTTP %d: %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("ntfy: HTTP %d", resp.StatusCode)
	}
	return nil
}
