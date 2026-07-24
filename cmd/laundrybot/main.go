// Command laundrybot is a TUI for booking laundry slots on Aptus portals.
// It also runs a headless mode (`--watch`) that polls the auto-book schedule
// and keeps the booking chain topped up.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/config"
	"github.com/iboqvist/laundrybot/internal/ical"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/tui"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func main() {
	headless := flag.Bool("watch", false, "run headless mode (poll the auto-book schedule)")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(),
			"Usage: %s [--watch]\n\n"+
				"  (no flags)   open the interactive TUI\n"+
				"  --watch      headless mode: poll the auto-book schedule every 30s\n",
			filepath.Base(os.Args[0]))
	}
	flag.Parse()

	envPath, err := config.EnvPath()
	if err != nil {
		fatal("config dir: %v", err)
	}
	loadEnvFile(envPath)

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
	icsPath, err := config.IcsPath()
	if err != nil {
		fatal("config dir: %v", err)
	}
	// Calendar.app calendar to mirror bookings into (macOS, optional).
	calendarName := os.Getenv("LAUNDRYBOT_CALENDAR")

	if *headless {
		runHeadless(baseURL, username, password, schedulePath, icsPath, calendarName)
		return
	}
	runTUI(baseURL, username, password, envPath, schedulePath, icsPath, calendarName)
}

func runTUI(baseURL, username, password, envPath, schedulePath, icsPath, calendarName string) {
	for {
		client := aptus.NewClient(baseURL, username, password)
		model := tui.New(client, schedulePath, icsPath, calendarName)

		final, err := tea.NewProgram(model).Run()
		if err != nil {
			fatal("%v", err)
		}

		m := final.(tui.Model)
		if m.LoginErr == nil {
			return
		}
		fmt.Printf("\nLogin failed: %v\n\n", m.LoginErr)
		username, password = promptCredentials()
		if err := saveEnvFile(envPath, baseURL, username, password); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save credentials: %v\n", err)
		}
		fmt.Println()
	}
}

func runHeadless(baseURL, username, password, schedulePath, icsPath, calendarName string) {
	sched, err := schedule.Load(schedulePath)
	if err != nil {
		fatal("load schedule: %v", err)
	}
	if !sched.Enabled {
		fmt.Println("Auto-book is off. Enable it in the TUI (or set \"enabled\": true in schedule.json) first.")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := aptus.NewClient(baseURL, username, password)
	fmt.Println("Logging in...")
	if err := client.Login(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		fatal("login failed: %v", err)
	}

	fmt.Printf("Auto-book on: %s. Polling every 30s.\n\n", sched.Summary())

	// exportCalendar mirrors bookings to the .ics file and, when configured,
	// into Calendar.app — on the first call, then only when content changed.
	pushed := false
	exportCalendar := func(bookings []aptus.Booking) {
		changed, err := ical.Write(icsPath, bookings, time.Now())
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not write %s: %v\n", icsPath, err)
			return
		}
		if calendarName == "" || (!changed && pushed) {
			return
		}
		pushed = true
		if err := ical.Push(ctx, calendarName, bookings, time.Now()); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: calendar push failed: %v\n", err)
		}
	}

	if bookings, err := client.GetMyBookings(ctx); err == nil {
		exportCalendar(bookings)
	}

	const poll = 30 * time.Second
	for {
		now := time.Now()
		ts := now.Format("15:04:05")

		booked, err := schedule.RunPass(ctx, client, sched, now)
		if err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "[%s] auto-book pass failed: %v\n", ts, err)
		}
		for _, b := range booked {
			fmt.Printf("\a[%s] ✓ Auto-booked: %s\n", ts, b.Desc())
		}

		if len(booked) > 0 {
			if bookings, err := client.GetMyBookings(ctx); err == nil {
				exportCalendar(bookings)
			}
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
