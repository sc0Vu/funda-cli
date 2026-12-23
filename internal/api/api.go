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
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/stats"
	"github.com/sc0vu/funda-cli/internal/store"
)

//go:embed ui
var uiFiles embed.FS

func init() {
	// Not in Go's built-in table; browsers want it for installable apps.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

const (
	defaultLimit = 50
	maxLimit     = 500
)

// Server answers API requests from one store.
type Server struct {
	Store *store.Store
	// Config is the monitor config, or nil when serve runs without one;
	// watch endpoints then report configured=false.
	Config     *monitor.Config
	ConfigPath string
	// HeartbeatFile is FUNDA_HEALTH_FILE, read for the last successful check.
	HeartbeatFile string
	// Monitor reports the in-process watch loop; nil without serve --watch.
	Monitor func() MonitorRun
	// AllowedHosts are extra Host header names (without port) accepted
	// besides loopback names, e.g. the host of a non-loopback --addr.
	AllowedHosts []string
	// Actions opens apply's Chrome window and records or removes
	// applications; nil disables those endpoints.
	Actions Actions
	// Agents and AgentToken serve remote "funda agent" processes; both
	// must be set or the agent endpoints answer 404.
	Agents     AgentQueue
	AgentToken string
}

// Handler returns the HTTP handler for the API (under /api/v1/) and the UI
// (everything else).
func (srv Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/listings", srv.listListings)
	mux.HandleFunc("GET /api/v1/listings/{source}/{id}", srv.getListing)
	mux.HandleFunc("GET /api/v1/sources", srv.listSources)
	mux.HandleFunc("GET /api/v1/cities", srv.listCities)
	mux.HandleFunc("GET /api/v1/stats", srv.listStats)
	mux.HandleFunc("GET /api/v1/watches", srv.listWatches)
	mux.HandleFunc("GET /api/v1/watches/{name}/matches", srv.watchMatches)
	mux.HandleFunc("GET /api/v1/notifications", srv.listNotifications)
	mux.HandleFunc("GET /api/v1/monitor", srv.monitorStatus)
	mux.HandleFunc("GET /api/v1/applications", srv.listApplications)
	mux.HandleFunc("POST /api/v1/apply/{source}/{id}", srv.action(srv.startApply))
	mux.HandleFunc("POST /api/v1/apply/{source}/{id}/finish", srv.action(srv.finishApply))
	mux.HandleFunc("POST /api/v1/apply/{source}/{id}/auto", srv.action(srv.autoApply))
	mux.HandleFunc("DELETE /api/v1/applications/{source}/{id}", srv.action(srv.forgetApplication))
	mux.HandleFunc("POST /api/v1/applications/{source}/{id}/withdraw", srv.action(srv.prepareWithdraw))
	mux.HandleFunc("POST /api/v1/withdrawals/{token}", srv.action(srv.confirmWithdraw))
	mux.HandleFunc("GET /api/v1/agent/jobs", srv.agentAuth(srv.nextAgentJob))
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}", srv.agentAuth(srv.reportAgentJob))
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

// middleware logs each request, rejects unexpected Host headers and turns
// panics into 500 responses.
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
		// A DNS rebinding page reaches us under its own host name: only
		// answer requests addressed to a loopback name or a configured host.
		if !srv.hostAllowed(r.Host) {
			writeError(rec, http.StatusMisdirectedRequest, "unexpected Host header; open the UI via 127.0.0.1 or localhost")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Listing text comes from scraped sites: allow only our own scripts,
		// plus OpenStreetMap tiles for the map.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https://tile.openstreetmap.org; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(rec, r)
	})
}

// hostAllowed reports whether a request Host header (with optional port)
// names a loopback host or one of srv.AllowedHosts.
func (srv Server) hostAllowed(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	if host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	for _, a := range srv.AllowedHosts {
		a = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(a, "["), "]"))
		if a != "" && a == host {
			return true
		}
	}
	return false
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
	if raw := v.Get("min_bedrooms"); raw != "" {
		if q.MinBedrooms, err = strconv.Atoi(raw); err != nil || q.MinBedrooms < 0 {
			return q, fmt.Errorf("min_bedrooms must be a whole number of 0 or more")
		}
	}
	if q.Limit, q.Offset, err = paging(v.Get("limit"), v.Get("offset")); err != nil {
		return q, err
	}
	switch q.Removed = v.Get("removed"); q.Removed {
	case "", store.RemovedInclude, store.RemovedOnly:
	default:
		return q, fmt.Errorf("removed must be include or only")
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

// paging parses limit (default 50, at most 500) and offset (default 0).
func paging(rawLimit, rawOffset string) (limit, offset int, err error) {
	limit = defaultLimit
	if rawLimit != "" {
		limit, err = strconv.Atoi(rawLimit)
		if err != nil || limit < 0 || limit > maxLimit {
			return 0, 0, fmt.Errorf("limit must be a whole number from 1 to %d", maxLimit)
		}
		if limit == 0 {
			limit = defaultLimit
		}
	}
	if rawOffset != "" {
		offset, err = strconv.Atoi(rawOffset)
		if err != nil || offset < 0 {
			return 0, 0, fmt.Errorf("offset must be a whole number of 0 or more")
		}
	}
	return limit, offset, nil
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
	// ApplyLimit is the site's cap on open applications, 0 for none.
	ApplyLimit int `json:"apply_limit,omitempty"`
	// Withdraw reports whether funda can remove an application on the site.
	Withdraw bool `json:"withdraw,omitempty"`
	// AutoApply reports whether funda can send an application by itself.
	AutoApply bool `json:"auto_apply,omitempty"`
}

func (srv Server) listSources(w http.ResponseWriter, r *http.Request) {
	out := []SourceInfo{}
	for _, k := range sources.Keys() {
		s, err := sources.Get(k)
		if err != nil {
			continue
		}
		info := SourceInfo{Key: s.Key(), Categories: s.Categories(), CityScoped: s.CityScoped()}
		if l, ok := s.(sources.ApplyLimiter); ok {
			info.ApplyLimit, _, _ = l.ApplyLimit()
		}
		_, info.Withdraw = s.(sources.Withdrawer)
		_, info.AutoApply = s.(sources.AutoApplier)
		out = append(out, info)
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

// listStats serves GET /api/v1/stats: listings on the market, new and
// gone per day, month or year (see STATS.md). Parameters follow "funda
// stats": source, category, city (comma separated), postcode, by, from, to,
// segment.
func (srv Server) listStats(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	f, err := stats.ParseFilter(v.Get("source"), v.Get("category"), v.Get("city"), v.Get("postcode"), v.Get("by"), v.Get("from"), v.Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if f.Segment, err = stats.ParseSegment(v.Get("segment"), f.Category); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rep, err := stats.Load(r.Context(), srv.Store, f)
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
