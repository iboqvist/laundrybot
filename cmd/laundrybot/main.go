// Command laundrybot is a TUI for booking laundry slots on Aptus portals.
//
// It also runs headless mode (`--watch`): polls targeted slot watches and the
// auto-book schedule without a TUI. Server mode (`--serve`) additionally
// exposes the HTTP API (see internal/api) so TUI and MCP clients can run as
// thin clients against it.
//
// Client mode: set LAUNDRYBOT_SERVER (and LAUNDRYBOT_SERVER_TOKEN) to point
// the TUI at a laundrybot server instead of the portal directly. When unset,
// the process talks to the portal itself.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/iboqvist/laundrybot/internal/api"
	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/config"
	"github.com/iboqvist/laundrybot/internal/ical"
	"github.com/iboqvist/laundrybot/internal/notify"
	"github.com/iboqvist/laundrybot/internal/remote"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/tui"
	"github.com/iboqvist/laundrybot/internal/watch"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func main() {
	headless := flag.Bool("watch", false, "run headless mode (poll slot watches and auto-book schedule)")
	serve := flag.Bool("serve", false, "server mode: expose the HTTP API for TUI/MCP clients and run the headless poller")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(),
			"Usage: %s [--watch] [--serve]\n\n"+
				"  (no flags)   open the interactive TUI\n"+
				"  --watch      headless mode: poll watches and the auto-book schedule every 30s\n"+
				"  --serve      server mode: headless polling plus the HTTP API on $LAUNDRYBOT_LISTEN (default :8080)\n"+
				"\n"+
				"Set LAUNDRYBOT_SERVER to run the TUI as a client of a --serve instance\n"+
				"(LAUNDRYBOT_SERVER_TOKEN authenticates); unset it to talk to the portal directly.\n",
			filepath.Base(os.Args[0]))
	}
	flag.Parse()

	envPath, err := config.EnvPath()
	if err != nil {
		fatal("config dir: %v", err)
	}
	loadEnvFile(envPath)

	icsPath, err := config.IcsPath()
	if err != nil {
		fatal("config dir: %v", err)
	}
	// Calendar.app calendar to mirror bookings into (macOS, optional).
	calendarName := os.Getenv("LAUNDRYBOT_CALENDAR")

	// Push channels that announce booked watches (each optional).
	notifier := notify.Multi{
		notify.Telegram{
			Token:  os.Getenv("LAUNDRYBOT_TELEGRAM_TOKEN"),
			ChatID: os.Getenv("LAUNDRYBOT_TELEGRAM_CHAT_ID"),
		},
		notify.Ntfy{
			URL:   os.Getenv("LAUNDRYBOT_NTFY_URL"),
			Topic: os.Getenv("LAUNDRYBOT_NTFY_TOPIC"),
			Token: os.Getenv("LAUNDRYBOT_NTFY_TOKEN"),
		},
	}

	// Client and state: remote (a laundrybot server) or local (the portal
	// plus config-dir files). reauth is non-nil only in local mode, where a
	// failed login can be fixed by re-prompting for credentials.
	client, store, reauth := setupClient(envPath)
	a := app{
		client:       client,
		store:        store,
		icsPath:      icsPath,
		calendarName: calendarName,
		notifier:     notifier,
	}

	switch {
	case *serve:
		if reauth == nil {
			fatal("--serve conflicts with LAUNDRYBOT_SERVER (that is a client setting)")
		}
		runServe(a)
	case *headless:
		runWatch(a)
	default:
		if err := runTUI(a, reauth); err != nil {
			fatal("%v", err)
		}
	}
}

// app bundles the long-lived collaborators every run mode needs.
type app struct {
	client       aptus.API
	store        state.Store
	icsPath      string
	calendarName string
	notifier     notify.Notifier
}

// setupClient returns the portal-facing client and the watch/schedule store.
// With LAUNDRYBOT_SERVER set they both talk to that server; otherwise the
// client talks to the Aptus portal directly (prompting for credentials on
// first launch) and state lives in the config dir.
func setupClient(envPath string) (client aptus.API, store state.Store, reauth func() aptus.API) {
	if serverURL := os.Getenv("LAUNDRYBOT_SERVER"); serverURL != "" {
		rc := remote.New(serverURL, os.Getenv("LAUNDRYBOT_SERVER_TOKEN"))
		fmt.Printf("Using laundrybot server %s\n", serverURL)
		return rc, rc, nil
	}

	baseURL := os.Getenv("APTUS_BASE_URL")
	username := os.Getenv("APTUS_USERNAME")
	password := os.Getenv("APTUS_PASSWORD")
	if baseURL == "" || username == "" || password == "" {
		fmt.Println("Let's set up your account.")
		fmt.Println()
		baseURL, username, password = promptSetup(baseURL, username, password)
		if err := saveEnvFile(envPath, baseURL, username, password); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save config: %v\n", err)
		} else {
			fmt.Printf("\nConfig saved to %s\n\n", envPath)
		}
	}

	schedulePath, err := config.SchedulePath()
	if err != nil {
		fatal("config dir: %v", err)
	}
	watchesPath, err := config.WatchesPath()
	if err != nil {
		fatal("config dir: %v", err)
	}

	reauth = func() aptus.API {
		username, password = promptCredentials()
		if err := saveEnvFile(envPath, baseURL, username, password); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save credentials: %v\n", err)
		}
		fmt.Println()
		return aptus.NewClient(baseURL, username, password)
	}
	return aptus.NewClient(baseURL, username, password),
		&state.File{WatchesPath: watchesPath, SchedulePath: schedulePath},
		reauth
}

func runTUI(a app, reauth func() aptus.API) error {
	for {
		model := tui.New(a.client, a.store, a.icsPath, a.calendarName).WithNotifier(a.notifier)

		final, err := tea.NewProgram(model).Run()
		if err != nil {
			return err
		}

		m := final.(tui.Model)
		if m.LoginErr == nil {
			return nil
		}
		fmt.Printf("\nLogin failed: %v\n\n", m.LoginErr)
		if reauth == nil {
			// Remote mode: the token/server config is wrong; the user must
			// fix it outside the TUI. Credentials cannot be re-prompted.
			return errors.New("fix LAUNDRYBOT_SERVER / LAUNDRYBOT_SERVER_TOKEN and retry")
		}
		a.client = reauth()
	}
}

// runWatch runs one headless polling pass loop. It exits after all watches
// resolve when Auto-book is off; with Auto-book enabled it keeps running.
func runWatch(a app) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sched, err := a.store.LoadSchedule(ctx)
	if err != nil {
		fatal("load schedule: %v", err)
	}
	watches, err := a.store.LoadWatches(ctx)
	if err != nil {
		fatal("load watches: %v", err)
	}
	if !sched.Enabled && len(watches) == 0 {
		fmt.Println("Nothing to monitor. Add a slot watch or enable Auto-book in the TUI first.")
		return
	}

	fmt.Println("Logging in...")
	if err := a.client.Login(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		fatal("login failed: %v", err)
	}

	fmt.Println("Polling every 30s.")
	printStatus(watches, sched, a.notifier)
	fmt.Println()

	pollLoop(ctx, a, true)
}

// runServe exposes the HTTP API and keeps polling watches/auto-book in the
// background. Unlike pure --watch it stays up even with nothing to monitor,
// so clients can add watches or enable the schedule at any time.
func runServe(a app) {
	token := os.Getenv("LAUNDRYBOT_SERVER_TOKEN")
	if token == "" {
		fatal("LAUNDRYBOT_SERVER_TOKEN must be set (clients authenticate with it as a bearer token)")
	}
	addr := os.Getenv("LAUNDRYBOT_LISTEN")
	if addr == "" {
		// Loopback by default: the API speaks plaintext HTTP, so exposing it
		// should be a deliberate choice (e.g. LAUNDRYBOT_LISTEN=:8080 inside
		// a container network behind a TLS-terminating reverse proxy).
		addr = "127.0.0.1:8080"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go pollLoop(ctx, a, false)

	srv := &http.Server{
		Addr:              addr,
		Handler:           api.New(a.client, a.store, token).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	fmt.Printf("Serving API on %s (polling watches/auto-book every 30s).\n", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatal("serve: %v", err)
	}
	fmt.Println("\nInterrupted. Exiting.")
}

func printStatus(watches []watch.Watch, sched schedule.Config, notifier notify.Notifier) {
	if len(watches) > 0 {
		fmt.Printf("Targeted watches: %d (these take priority over Auto-book).\n", len(watches))
		for _, w := range watches {
			fmt.Printf("  ◎ %s\n", w.Desc())
		}
	}
	if sched.Enabled {
		fmt.Printf("Auto-book on: %s.\n", sched.Summary())
	}
	if notifier.Enabled() {
		fmt.Println("Push notifications on for watched slots.")
	}
}

// pollLoop checks watches and the auto-book schedule every 30s. State is
// (re)read from the store each pass, so watches added or a schedule enabled
// by a client (or by editing the files) take effect within one poll.
// exitWhenIdle ends the loop once nothing is left to monitor.
func pollLoop(ctx context.Context, a app, exitWhenIdle bool) {
	// exportCalendar mirrors bookings to the .ics file and, when configured,
	// into Calendar.app — on the first call, then only when content changed.
	pushed := false
	exportCalendar := func(bookings []aptus.Booking) {
		changed, err := ical.Write(a.icsPath, bookings, time.Now())
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not write %s: %v\n", a.icsPath, err)
			return
		}
		if a.calendarName == "" || (!changed && pushed) {
			return
		}
		pushed = true
		if err := ical.Push(ctx, a.calendarName, bookings, time.Now()); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: calendar push failed: %v\n", err)
		}
	}

	const poll = 30 * time.Second
	firstPass := true
	for {
		now := time.Now()
		ts := now.Format("15:04:05")

		watches, watchErr := a.store.LoadWatches(ctx)
		sched, schedErr := a.store.LoadSchedule(ctx)

		bookedAny := false
		switch {
		case watchErr != nil:
			fmt.Fprintf(os.Stderr, "[%s] load watches: %v\n", ts, watchErr)
		case len(watches) > 0:
			result := watch.RunPass(ctx, a.client, watches, now)
			if len(result.Booked) > 0 || result.Expired > 0 {
				// Remove resolved watches by identity (delta) rather than
				// overwriting the list, so a watch added concurrently by a
				// client is never clobbered.
				toRemove := append([]watch.Watch(nil), result.Booked...)
				for _, w := range watches {
					if watch.Expired(w, now) {
						toRemove = append(toRemove, w)
					}
				}
				if _, err := a.store.RemoveWatches(ctx, toRemove); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: could not save watches: %v\n", err)
				}
			}
			for _, w := range result.Booked {
				bookedAny = true
				fmt.Printf("\a[%s] ✓ Watched slot booked: %s\n", ts, w.Desc())
				if err := a.notifier.Send(ctx, "Watched slot booked: "+w.Desc()); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: notification failed: %v\n", err)
				}
			}
			if result.Expired > 0 {
				fmt.Printf("[%s] %d watch(es) expired\n", ts, result.Expired)
			}
		case schedErr != nil:
			// Only consulted when no watches are active: a broken schedule
			// config must not stop watches from being polled.
			fmt.Fprintf(os.Stderr, "[%s] load schedule: %v\n", ts, schedErr)
		case sched.Enabled:
			booked, err := schedule.RunPass(ctx, a.client, sched, now)
			if err != nil && !errors.Is(err, context.Canceled) {
				fmt.Fprintf(os.Stderr, "[%s] auto-book pass failed: %v\n", ts, err)
			}
			for _, b := range booked {
				bookedAny = true
				fmt.Printf("\a[%s] ✓ Auto-booked: %s\n", ts, b.Desc())
				if err := a.notifier.Send(ctx, "Auto-booked: "+b.Desc()); err != nil {
					fmt.Fprintf(os.Stderr, "Warning: notification failed: %v\n", err)
				}
			}
		}

		// Calendar.app integration is optional and may block while macOS starts
		// the app. Always run the booking pass first, then do the initial sync
		// (and subsequent syncs after a successful booking) so Calendar can
		// never gate auto-booking at startup.
		if firstPass || bookedAny {
			if bookings, err := a.client.GetMyBookings(ctx); err == nil {
				exportCalendar(bookings)
			}
		}
		firstPass = false
		if exitWhenIdle && schedErr == nil && watchErr == nil && !sched.Enabled && len(watches) == 0 {
			fmt.Println("All watches resolved. Exiting.")
			return
		}

		select {
		case <-ctx.Done():
			fmt.Println("\nInterrupted. Exiting.")
			return
		case <-time.After(poll):
		}
	}
}

// promptSetup prompts for any of baseURL/username/password that are still
// empty. Returns the resolved triple.
func promptSetup(baseURL, username, password string) (string, string, string) {
	if baseURL == "" {
		baseURL = promptBaseURL()
	}
	if username == "" || password == "" {
		username, password = promptCredentials()
	}
	return baseURL, username, password
}

// promptBaseURL reads the portal URL from stdin. Exits if empty.
func promptBaseURL() string {
	fmt.Println("Enter the URL of your Aptus portal.")
	fmt.Println("Example: https://portal.example.com/AptusPortal")
	fmt.Print("URL: ")
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		fatal("could not read URL")
	}
	url := strings.TrimSpace(scanner.Text())
	if url == "" {
		fatal("portal URL is required")
	}
	return url
}

// promptCredentials reads a username (visible) and password (hidden) from the
// terminal. Exits the process if either is empty.
func promptCredentials() (string, string) {
	fmt.Print("Username: ")
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		fatal("could not read username")
	}
	username := strings.TrimSpace(scanner.Text())

	fmt.Print("Password: ")
	pw, err := readPassword()
	fmt.Println()
	if err != nil {
		fatal("could not read password: %v", err)
	}

	if username == "" || pw == "" {
		fatal("username and password are required")
	}
	return username, pw
}

func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		// Not a TTY — fall back to plain stdin read so e.g. CI / piped input still works.
		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() {
			return "", errors.New("no input")
		}
		return strings.TrimSpace(scanner.Text()), scanner.Err()
	}
	b, err := term.ReadPassword(fd)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// loadEnvFile reads KEY=VALUE lines from path and sets them in the environment
// without overwriting existing values. Missing files are ignored.
func loadEnvFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if os.Getenv(key) == "" {
			os.Setenv(key, strings.TrimSpace(val))
		}
	}
}

// saveEnvFile writes the credentials to path, preserving any other KEY=VALUE
// lines (e.g. LAUNDRYBOT_CALENDAR) and comments already in the file.
func saveEnvFile(path, baseURL, username, password string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	managed := map[string]string{
		"APTUS_BASE_URL": baseURL,
		"APTUS_USERNAME": username,
		"APTUS_PASSWORD": password,
	}
	var lines []string
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			trimmed := strings.TrimPrefix(strings.TrimSpace(line), "export ")
			if key, _, ok := strings.Cut(trimmed, "="); ok {
				if _, isManaged := managed[strings.TrimSpace(key)]; isManaged {
					continue // rewritten below with the new value
				}
			}
			lines = append(lines, line)
		}
	}
	for _, key := range []string{"APTUS_BASE_URL", "APTUS_USERNAME", "APTUS_PASSWORD"} {
		lines = append(lines, key+"="+managed[key])
	}
	content := strings.Join(lines, "\n") + "\n"

	// O_TRUNC + explicit perm so an existing file with looser bits gets tightened.
	// (os.WriteFile preserves existing permissions.)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "laundrybot: "+format+"\n", args...)
	os.Exit(1)
}
