// Package api serves the local JSON API and the embedded web UI used by
// `funda serve`. Handlers only read the store; they never run the CLI.
//
// The server is meant for personal use on localhost and has no
// authentication. Every request passes through Handler's middleware, which is
// the place to add a token check if the server is ever exposed.
package api

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

//go:embed ui
var uiFiles embed.FS

const (
	defaultLimit = 50
	maxLimit     = 500
)

// Server answers API requests from one store.
type Server struct {
	Store *store.Store
}

// Handler returns the HTTP handler for the API (under /api/v1/) and the UI
// (everything else).
func (srv Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/listings", srv.listListings)
	mux.HandleFunc("GET /api/v1/listings/{source}/{id}", srv.getListing)
	mux.HandleFunc("GET /api/v1/sources", srv.listSources)
	mux.HandleFunc("GET /api/v1/cities", srv.listCities)
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "unknown API endpoint")
	})
	ui, err := fs.Sub(uiFiles, "ui")
	if err != nil {
		panic(err) // the embedded folder always exists
	}
	files := http.FileServerFS(ui)
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Embedded files have no modification time: make browsers revalidate
		// so a new binary's UI shows up at once.
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}))
	return srv.middleware(mux)
}

// middleware logs each request and turns panics into 500 responses.
func (srv Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		log := logging.From(r.Context())
		defer func() {
			if v := recover(); v != nil {
				log.Error("api handler panic", "path", r.URL.Path, "panic", fmt.Sprint(v))
				writeError(rec, http.StatusInternalServerError, "internal error")
			}
			log.Debug("api request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "duration", time.Since(started).Round(time.Millisecond).String())
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Listing text comes from scraped sites: allow only our own scripts,
		// plus OpenStreetMap tiles for the map.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https://tile.openstreetmap.org; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(rec, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// ListingRow is one search result. Its fields match `funda search --json`.
type ListingRow struct {
	model.Listing
	HasDetails bool `json:"has_details"`
}

// ListingPage is the response of GET /api/v1/listings. NextOffset is the
// offset of the next page, or null on the last page.
type ListingPage struct {
	Items      []ListingRow `json:"items"`
	Limit      int          `json:"limit"`
	Offset     int          `json:"offset"`
	NextOffset *int         `json:"next_offset"`
}

func (srv Server) listListings(w http.ResponseWriter, r *http.Request) {
	q, err := parseSearch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := q.Limit
	// Ask for one extra row to learn whether another page exists.
	q.Limit = limit + 1
	items, err := srv.Store.Search(r.Context(), q)
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	page := ListingPage{Items: make([]ListingRow, 0, len(items)), Limit: limit, Offset: q.Offset}
	if len(items) > limit {
		items = items[:limit]
		next := q.Offset + limit
		page.NextOffset = &next
	}
	for _, l := range items {
		page.Items = append(page.Items, ListingRow{Listing: l, HasDetails: l.HasDetails})
	}
	writeJSON(w, http.StatusOK, page)
}

// parseSearch reads the listing filters from the query string. Parameter
// names follow the CLI flags with underscores: source, city, category,
// postcode, min_price, max_price, min_area, min_bedrooms, details
// (fetched|unfetched), limit and offset.
func parseSearch(r *http.Request) (store.SearchQuery, error) {
	v := r.URL.Query()
	q := store.SearchQuery{
		Source:   strings.ToLower(strings.TrimSpace(v.Get("source"))),
		City:     strings.TrimSpace(v.Get("city")),
		Category: model.NormalizeCategory(v.Get("category")),
		Limit:    defaultLimit,
	}
	if q.Source != "" && q.Source != "all" {
		if _, err := sources.Get(q.Source); err != nil {
			return q, err
		}
	}
	switch q.Category {
	case "", "all", "rent", "buy", "newbuild":
	default:
		return q, fmt.Errorf("unknown category %q (use rent, buy, newbuild or all)", v.Get("category"))
	}
	postcodes, err := model.ParsePostcodes(v.Get("postcode"))
	if err != nil {
		return q, err
	}
	q.Postcodes = postcodes
	for _, f := range []struct {
		name string
		dst  *float64
	}{{"min_price", &q.MinPrice}, {"max_price", &q.MaxPrice}, {"min_area", &q.MinArea}} {
		if *f.dst, err = floatParam(v.Get(f.name), f.name); err != nil {
			return q, err
		}
	}
	for _, f := range []struct {
		name string
		dst  *int
		max  int
	}{{"min_bedrooms", &q.MinBedrooms, 0}, {"limit", &q.Limit, maxLimit}, {"offset", &q.Offset, 0}} {
		raw := v.Get(f.name)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return q, fmt.Errorf("%s must be a whole number of 0 or more", f.name)
		}
		if f.max > 0 && n > f.max {
			return q, fmt.Errorf("%s must be at most %d", f.name, f.max)
		}
		*f.dst = n
	}
	if q.Limit == 0 {
		q.Limit = defaultLimit
	}
	switch v.Get("details") {
	case "", "any":
	case "fetched":
		q.Fetched = true
	case "unfetched":
		q.Unfetched = true
	default:
		return q, fmt.Errorf("details must be fetched, unfetched or any")
	}
	if q.Unfetched && (len(q.Postcodes) > 0 || q.MinPrice > 0 || q.MaxPrice > 0 || q.MinArea > 0 || q.MinBedrooms > 0) {
		return q, fmt.Errorf("details=unfetched cannot be combined with postcode, price, area or bedroom filters: those are only known after fetching details")
	}
	return q, nil
}

func floatParam(raw, name string) (float64, error) {
	if raw == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("%s must be a number of 0 or more", name)
	}
	return f, nil
}

// ListingDetail is the response of GET /api/v1/listings/{source}/{id}.
type ListingDetail struct {
	ListingRow
	FirstSeenAt   string               `json:"first_seen_at,omitempty"`
	LastSeenAt    string               `json:"last_seen_at,omitempty"`
	RentalDetails *model.RentalDetails `json:"rental_details,omitempty"`
	Lifecycle     *store.Lifecycle     `json:"lifecycle,omitempty"`
	PriceDrops    []store.PriceDrop    `json:"price_drops"`
	AppliedAt     string               `json:"applied_at,omitempty"`
}

func (srv Server) getListing(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	source := strings.ToLower(r.PathValue("source"))
	id := r.PathValue("id")
	if _, err := sources.Get(source); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	items, err := srv.Store.Search(ctx, store.SearchQuery{Source: source, ID: id, Limit: 1})
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	if len(items) == 0 {
		writeError(w, http.StatusNotFound, fmt.Sprintf("listing %s/%s not found", source, id))
		return
	}
	l := items[0]
	out := ListingDetail{ListingRow: ListingRow{Listing: l, HasDetails: l.HasDetails}, PriceDrops: []store.PriceDrop{}}
	if ref, err := srv.Store.GetRef(ctx, source, id); err == nil {
		out.FirstSeenAt = formatTime(ref.FirstSeenAt)
		out.LastSeenAt = formatTime(ref.LastSeenAt)
	}
	if d, err := srv.Store.RentalDetails(ctx, source, id); err == nil {
		out.RentalDetails = &d
	} else if !errors.Is(err, sql.ErrNoRows) {
		srv.internalError(w, r, err)
		return
	}
	lc, ok, err := srv.Store.Lifecycle(ctx, source, id)
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	if ok {
		out.Lifecycle = &lc
	}
	drops, err := srv.Store.PriceDrops(ctx, source, id)
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	if drops != nil {
		out.PriceDrops = drops
	}
	if out.AppliedAt, err = srv.Store.AppliedAt(ctx, source, id); err != nil {
		srv.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SourceInfo describes one registered source.
type SourceInfo struct {
	Key        string   `json:"key"`
	Categories []string `json:"categories"`
	CityScoped bool     `json:"city_scoped"`
}

func (srv Server) listSources(w http.ResponseWriter, r *http.Request) {
	out := []SourceInfo{}
	for _, k := range sources.Keys() {
		s, err := sources.Get(k)
		if err != nil {
			continue
		}
		out = append(out, SourceInfo{Key: s.Key(), Categories: s.Categories(), CityScoped: s.CityScoped()})
	}
	writeJSON(w, http.StatusOK, out)
}

func (srv Server) listCities(w http.ResponseWriter, r *http.Request) {
	cities, err := srv.Store.Cities(r.Context())
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	if cities == nil {
		cities = []store.CityCount{}
	}
	writeJSON(w, http.StatusOK, cities)
}

func (srv Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	logging.From(r.Context()).Error("api request failed", "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
