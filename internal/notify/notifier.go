// Package notify sends short push messages about booking events.
package notify

import (
	"context"
	"errors"
	"strings"
)

// Notifier delivers a short message about a booking event.
type Notifier interface {
	// Enabled reports whether the notifier is configured. Disabled notifiers
	// are skipped by Send callers and by Multi.
	Enabled() bool
	// Send delivers text. It is a no-op when the notifier is not Enabled.
	Send(ctx context.Context, text string) error
}

// Multi fans a message out to every enabled notifier. A failure in one does
// not prevent delivery to the others; all errors are returned joined.
type Multi []Notifier

// Enabled reports whether at least one notifier is enabled.
func (m Multi) Enabled() bool {
	for _, n := range m {
		if n != nil && n.Enabled() {
			return true
		}
	}
	return false
}

// Send delivers text to each enabled notifier.
func (m Multi) Send(ctx context.Context, text string) error {
	var errs []error
	for _, n := range m {
		if n == nil || !n.Enabled() {
			continue
		}
		if err := n.Send(ctx, text); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// redact replaces secret substrings in an error message.
func redact(err error, prefix string, secrets ...string) error {
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "<redacted>")
		}
	}
	return errors.New(prefix + ": " + msg)
}
