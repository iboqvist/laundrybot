// Package api exposes a laundrybot server's portal client and watch/schedule
// state over HTTP, so the TUI and MCP server can run as thin clients against
// it (see internal/remote).
//
// Every route requires `Authorization: Bearer <token>`.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/iboqvist/laundrybot/internal/aptus"
	"github.com/iboqvist/laundrybot/internal/schedule"
	"github.com/iboqvist/laundrybot/internal/state"
	"github.com/iboqvist/laundrybot/internal/watch"
)

// Server is the HTTP API handler.
type Server struct {
	client aptus.API
	store  state.Store
	token  string
}

// New returns a Server authenticating callers with token.
func New(client aptus.API, store state.Store, token string) *Server {
	return &Server{client: client, store: store, token: token}
}

// Handler returns the authenticated HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/ping", s.handlePing)
	mux.HandleFunc("GET /api/bookings", s.handleBookings)
	mux.HandleFunc("GET /api/slots", s.handleSlots)
	mux.HandleFunc("GET /api/groups", s.handleGroups)
	mux.HandleFunc("GET /api/calendar", s.handleCalendar)
	mux.HandleFunc("POST /api/book", s.handleBook)
	mux.HandleFunc("POST /api/unbook", s.handleUnbook)
	mux.HandleFunc("GET /api/watches", s.handleGetWatches)
	mux.HandleFunc("POST /api/watches", s.handleAddWatch)
	mux.HandleFunc("DELETE /api/watches", s.handleRemoveWatch)
	mux.HandleFunc("POST /api/watches/remove", s.handleRemoveWatches)
	mux.HandleFunc("GET /api/schedule", s.handleGetSchedule)
	mux.HandleFunc("PUT /api/schedule", s.handlePutSchedule)
	return s.auth(mux)
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handlePing(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleBookings(w http.ResponseWriter, r *http.Request) {
	bookings, err := s.client.GetMyBookings(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, bookings)
}

func (s *Server) handleSlots(w http.ResponseWriter, r *http.Request) {
	count, _ := strconv.Atoi(r.URL.Query().Get("count"))
	if count <= 0 {
		count = 10
	}
	if count > 50 {
		count = 50
	}
	slots, err := s.client.GetFirstAvailable(r.Context(), count)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, slots)
}

func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.client.GetBookingGroups(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, groups)
}

func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	groupID, err := strconv.Atoi(r.URL.Query().Get("group_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	days, err := s.client.GetWeekCalendar(r.Context(), groupID, r.URL.Query().Get("pass_date"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, days)
}

func (s *Server) handleBook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PassNo   int    `json:"pass_no"`
		PassDate string `json:"pass_date"`
		GroupID  int    `json:"group_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.PassDate == "" || req.GroupID == 0 {
		writeError(w, http.StatusBadRequest, "pass_date and group_id are required")
		return
	}
	if err := s.client.BookSlot(r.Context(), req.PassNo, req.PassDate, req.GroupID); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleUnbook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BookingID int `json:"booking_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.BookingID == 0 {
		writeError(w, http.StatusBadRequest, "booking_id is required")
		return
	}
	if err := s.client.Unbook(r.Context(), req.BookingID); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetWatches(w http.ResponseWriter, r *http.Request) {
	watches, err := s.store.LoadWatches(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeWatches(w, watches)
}

func (s *Server) handleAddWatch(w http.ResponseWriter, r *http.Request) {
	var w0 watch.Watch
	if err := json.NewDecoder(r.Body).Decode(&w0); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	watches, err := s.store.AddWatch(r.Context(), w0)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeWatches(w, watches)
}

func (s *Server) handleRemoveWatch(w http.ResponseWriter, r *http.Request) {
	index, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid index")
		return
	}
	watches, err := s.store.RemoveWatch(r.Context(), index)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, state.ErrNoSuchWatch) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	writeWatches(w, watches)
}

func (s *Server) handleRemoveWatches(w http.ResponseWriter, r *http.Request) {
	var toRemove []watch.Watch
	if err := json.NewDecoder(r.Body).Decode(&toRemove); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	watches, err := s.store.RemoveWatches(r.Context(), toRemove)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeWatches(w, watches)
}

func writeWatches(w http.ResponseWriter, watches []watch.Watch) {
	if watches == nil {
		watches = []watch.Watch{}
	}
	writeJSON(w, http.StatusOK, watches)
}

func (s *Server) handleGetSchedule(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.LoadSchedule(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handlePutSchedule(w http.ResponseWriter, r *http.Request) {
	cfg := schedule.Default()
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid schedule: "+err.Error())
		return
	}
	if err := s.store.SaveSchedule(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// DecodeError extracts the error message from an API error response body.
// Exposed for the remote client.
func DecodeError(body []byte, fallback string) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	if fallback != "" {
		return fallback
	}
	return "request failed"
}
