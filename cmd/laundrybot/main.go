// Command laundrybot is a TUI for booking laundry slots on Aptus portals.
// It also runs a headless watch mode (`--watch`) that polls for queued slots
// and auto-books them when they free up.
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
	"github.com/iboqvist/laundrybot/internal/tui"
	"github.com/iboqvist/laundrybot/internal/watch"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

func main() {
	headless := flag.Bool("watch", false, "run headless watch mode (poll watched slots and auto-book)")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(),
			"Usage: %s [--watch]\n\n"+
				"  (no flags)   open the interactive TUI\n"+
				"  --watch      headless mode: poll watched slots every 30s and exit when all resolve\n",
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

	watchesPath, err := config.WatchesPath()
	if err != nil {
		fatal("config dir: %v", err)
	}

	if *headless {
		runHeadlessWatch(baseURL, username, password, watchesPath)
		return
	}
	runTUI(baseURL, username, password, envPath, watchesPath)
}

func runTUI(baseURL, username, password, envPath, watchesPath string) {
	for {
		client := aptus.NewClient(baseURL, username, password)
		model := tui.New(client, watchesPath)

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

func runHeadlessWatch(baseURL, username, password, watchesPath string) {
	watches, err := watch.Load(watchesPath)
	if err != nil {
		fatal("load watches: %v", err)
	}
	if len(watches) == 0 {
		fmt.Println("No active watches. Use the TUI to set up watches first.")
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

	fmt.Printf("Watching %d slot(s). Polling every 30s.\n", len(watches))
	for _, w := range watches {
		fmt.Printf("  ◎ %s\n", w.Desc())
	}
	fmt.Println()

	const poll = 30 * time.Second
	for len(watches) > 0 {
		now := time.Now()
		res := watch.RunPass(ctx, client, watches, now)

		ts := now.Format("15:04:05")
		for _, w := range res.Booked {
			fmt.Printf("\a[%s] ✓ Booked: %s\n", ts, w.Desc())
		}
		if res.Expired > 0 {
			fmt.Printf("[%s] %d watch(es) expired\n", ts, res.Expired)
		}

		if len(res.Booked) > 0 || res.Expired > 0 {
			if err := watch.Save(watchesPath, res.Remaining); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: could not save watches: %v\n", err)
			}
		}
		watches = res.Remaining

		if len(watches) == 0 {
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

func saveEnvFile(path, baseURL, username, password string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	content := fmt.Sprintf("APTUS_BASE_URL=%s\nAPTUS_USERNAME=%s\nAPTUS_PASSWORD=%s\n",
		baseURL, username, password)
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
