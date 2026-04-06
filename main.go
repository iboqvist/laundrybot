package main

import (
	"bufio"
	"fmt"
	"laundrybot/aptus"
	"laundrybot/tui"
	"os"
	"strings"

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

	client := aptus.NewClient(baseURL, username, password)
	model := tui.New(client)

	p := tea.NewProgram(model)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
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
