package main

import (
	"bufio"
	"fmt"
	"laundrybot/aptus"
	"laundrybot/tui"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	loadEnvFile(".env")

	baseURL := envOr("APTUS_BASE_URL", "https://portal.example.com/AptusPortal")
	username := os.Getenv("APTUS_USERNAME")
	password := os.Getenv("APTUS_PASSWORD")

	if username == "" || password == "" {
		fmt.Println("No credentials found. Let's set up your account.\n")
		username = prompt("Username (e.g. 1234-5678-901): ")
		password = prompt("Password: ")
		if username == "" || password == "" {
			fmt.Fprintln(os.Stderr, "Username and password are required.")
			os.Exit(1)
		}
		if err := writeEnvFile(".env", baseURL, username, password); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save .env: %v\n", err)
		} else {
			fmt.Println("\nCredentials saved to .env")
		}
		fmt.Println()
	}

	// Headless watch mode
	if len(os.Args) > 1 && os.Args[1] == "--watch" {
		runHeadlessWatch(baseURL, username, password)
		return
	}

	for {
		client := aptus.NewClient(baseURL, username, password)
		model := tui.New(client)

		p := tea.NewProgram(model)
		m, err := p.Run()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}

		final := m.(tui.Model)
		if final.LoginErr == nil {
			break
		}

		fmt.Printf("\nLogin failed: %v\n\n", final.LoginErr)
		username = prompt("Username: ")
		password = prompt("Password: ")
		if username == "" || password == "" {
			fmt.Fprintln(os.Stderr, "Username and password are required.")
			os.Exit(1)
		}
		if err := writeEnvFile(".env", baseURL, username, password); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save .env: %v\n", err)
		} else {
			fmt.Println("Credentials saved to .env")
		}
		fmt.Println()
	}
}

func runHeadlessWatch(baseURL, username, password string) {
	watches := tui.LoadWatches(tui.WatchesFile)
	if len(watches) == 0 {
		fmt.Println("No active watches. Use the TUI to set up watches first.")
		return
	}

	client := aptus.NewClient(baseURL, username, password)
	fmt.Printf("Logging in...\n")
	if err := client.Login(); err != nil {
		fmt.Fprintf(os.Stderr, "Login failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Watching %d slot(s). Polling every 30s.\n", len(watches))
	for _, w := range watches {
		fmt.Printf("  ◎ %s  %s  %s\n", tui.FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName)
	}
	fmt.Println()

	bookURLRe := regexp.MustCompile(`passNo=(\d+)&passDate=([\d-]+)&bookingGroupId=(\d+)`)

	type calKey struct {
		groupID  int
		passDate string
	}

	for len(watches) > 0 {
		now := time.Now()
		var remaining []tui.Watch
		calCache := map[calKey][]aptus.DaySlots{}

		for _, w := range watches {
			if tui.WatchExpired(w, now) {
				ts := now.Format("15:04:05")
				fmt.Printf("[%s] Expired: %s %s\n", ts, tui.FormatDateSv(w.TargetDate), w.TimeSlot)
				continue
			}

			key := calKey{w.GroupID, w.PassDate}
			days, ok := calCache[key]
			if !ok {
				var err error
				days, err = client.GetWeekCalendar(w.GroupID, w.PassDate)
				if err != nil {
					remaining = append(remaining, w)
					continue
				}
				calCache[key] = days
			}

			if w.DayIdx >= len(days) || w.TimeIdx >= len(days[w.DayIdx].Intervals) {
				remaining = append(remaining, w)
				continue
			}

			iv := days[w.DayIdx].Intervals[w.TimeIdx]
			if iv.Status == "free" && iv.BookURL != "" {
				if match := bookURLRe.FindStringSubmatch(iv.BookURL); len(match) > 3 {
					passNo, _ := strconv.Atoi(match[1])
					passDate := match[2]
					groupID, _ := strconv.Atoi(match[3])
					if err := client.BookSlot(passNo, passDate, groupID); err == nil {
						ts := now.Format("15:04:05")
						fmt.Printf("\a[%s] ✓ Booked: %s %s @ %s\n", ts,
							tui.FormatDateSv(w.TargetDate), w.TimeSlot, w.GroupName)
						delete(calCache, key)
						continue
					}
				}
			}
			remaining = append(remaining, w)
		}

		watches = remaining
		tui.SaveWatches(tui.WatchesFile, watches)

		if len(watches) == 0 {
			fmt.Println("All watches resolved. Exiting.")
			break
		}

		time.Sleep(30 * time.Second)
	}
}

func prompt(label string) string {
	fmt.Print(label)
	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text())
	}
	return ""
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Strip optional "export " prefix
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		// Only set if not already in environment
		if os.Getenv(key) == "" {
			os.Setenv(key, val)
		}
	}
}

func writeEnvFile(path, baseURL, username, password string) error {
	content := fmt.Sprintf("APTUS_BASE_URL=%s\nAPTUS_USERNAME=%s\nAPTUS_PASSWORD=%s\n",
		baseURL, username, password)
	return os.WriteFile(path, []byte(content), 0600)
}
