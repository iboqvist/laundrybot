// Package notify sends short push messages about booking events.
package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const telegramAPI = "https://api.telegram.org"

// Telegram sends messages through a Telegram bot. The zero value is disabled:
// Send is a no-op until both Token and ChatID are set.
type Telegram struct {
	Token  string // bot token from @BotFather
	ChatID string // chat to message (numeric id or @channelname)

	// BaseURL overrides the Bot API host; empty means api.telegram.org.
	BaseURL string
	// HTTP overrides the client; nil means a client with a 15s timeout.
	HTTP *http.Client
}

// Enabled reports whether both the token and the chat are configured.
func (t Telegram) Enabled() bool {
	return t.Token != "" && t.ChatID != ""
}

// Send posts text to the configured chat. It returns nil without doing
// anything when the notifier is not Enabled.
func (t Telegram) Send(ctx context.Context, text string) error {
	if !t.Enabled() {
		return nil
	}
	base := t.BaseURL
	if base == "" {
		base = telegramAPI
	}
	client := t.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	form := url.Values{"chat_id": {t.ChatID}, "text": {text}}
	endpoint := strings.TrimRight(base, "/") + "/bot" + t.Token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return t.redact(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return t.redact(err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var reply struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(body, &reply)
	if resp.StatusCode != http.StatusOK || !reply.OK {
		if reply.Description != "" {
			return fmt.Errorf("telegram: %s", reply.Description)
		}
		return fmt.Errorf("telegram: HTTP %d", resp.StatusCode)
	}
	return nil
}

// redact strips the bot token from transport errors, which embed the full
// request URL.
func (t Telegram) redact(err error) error {
	return fmt.Errorf("telegram: %s", strings.ReplaceAll(err.Error(), t.Token, "<token>"))
}
