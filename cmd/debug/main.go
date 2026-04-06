package main

import (
	"fmt"
	"io"
	"laundrybot/aptus"
	"net/http"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

func main() {
	client := aptus.NewClient(
		"https://portal.example.com/AptusPortal",
		"0000-0000-000",
		"0000-0000-000",
	)

	fmt.Println("Logging in...")
	if err := client.Login(); err != nil {
		fmt.Printf("Login failed: %v\n", err)
		return
	}
	fmt.Println("Login OK!")

	// Try fetching the main CustomerBooking page and look for group info in the JS/HTML
	httpClient := client.HTTPClient()
	base := "https://portal.example.com/AptusPortal"

	// 1. Check the JSON endpoints
	for _, path := range []string{
		"/CustomerBooking/JsonGetSingleCustomerCategoryId?_=1",
		"/CustomerBooking/JsonGetSingleCustomerLocationGroupId?categoryId=35&_=1",
	} {
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Header.Set("User-Agent", "Mozilla/5.0")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		resp, err := httpClient.Do(req)
		if err != nil {
			fmt.Printf("Error: %v\n", err)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		fmt.Printf("GET %s -> %d: %s\n", path, resp.StatusCode, string(body))
	}

	// 2. Check the CustomerBooking page for group selection dialogs
	req, _ := http.NewRequest("GET", base+"/CustomerBooking", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := httpClient.Do(req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	defer resp.Body.Close()
	doc, _ := goquery.NewDocumentFromReader(resp.Body)

	// Look for scripts that reference bookingGroupId or locationGroup
	doc.Find("script").Each(func(_ int, s *goquery.Selection) {
		text := s.Text()
		if strings.Contains(text, "bookingGroupId") || strings.Contains(text, "locationGroup") || strings.Contains(text, "categoryId") {
			// Trim to relevant snippet
			if len(text) > 500 {
				text = text[:500] + "..."
			}
			fmt.Printf("\nScript with group refs:\n%s\n", text)
		}
	})

	// 3. Try the FirstAvailable page to discover all group IDs
	fmt.Println("\n--- Groups from FirstAvailable ---")
	slots, _ := client.GetFirstAvailable(30)
	seen := map[int]string{}
	for _, s := range slots {
		key := s.BookingGroupID
		if _, ok := seen[key]; !ok {
			seen[key] = fmt.Sprintf("%s - %s", s.Location, s.Group)
			fmt.Printf("  Group %d: %s - %s\n", key, s.Location, s.Group)
		}
	}
}
