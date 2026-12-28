package api

import (
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/store"
)

// MonitorRun is the state of the watch loop running inside `funda serve
// --watch`. Times are RFC 3339; empty when not yet known.
type MonitorRun struct {
	Interval       string `json:"interval"`
	Notify         bool   `json:"notify"`
	Cycles         int    `json:"cycles"`
	CheckRunning   bool   `json:"check_running"`
	LastStartedAt  string `json:"last_started_at,omitempty"`
	LastFinishedAt string `json:"last_finished_at,omitempty"`
	LastDuration   string `json:"last_duration,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	NextRunAt      string `json:"next_run_at,omitempty"`
}

// ProviderRef names a notification destination without its settings.
type ProviderRef struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// WatchInfo is one watch from the monitor config with its alert counts.
type WatchInfo struct {
	Name          string         `json:"name"`
	Source        string         `json:"source"`
	Category      string         `json:"category"`
	Cities        []string       `json:"cities"`
	Postcodes     []string       `json:"postcodes"`
	MaxPrice      float64        `json:"max_price"`
	MinArea       float64        `json:"min_area"`
	MinBedrooms   int            `json:"min_bedrooms"`
	MaxFloodDepth *float64       `json:"max_flood_depth,omitempty"`
	ShowFlood     bool           `json:"show_flood,omitempty"`
	MinSafety     *int           `json:"min_safety,omitempty"`
	ShowArea      bool           `json:"show_area,omitempty"`
	Notify        []ProviderRef  `json:"notify"`
	Initialized   bool           `json:"initialized"`
	Notifications map[string]int `json:"notifications"`
}

// WatchList is the response of GET /api/v1/watches. Configured is false
// when serve runs without a monitor config.
type WatchList struct {
	Configured bool        `json:"configured"`
	ConfigPath string      `json:"config_path,omitempty"`
	Watches    []WatchInfo `json:"watches"`
}

func (srv Server) listWatches(w http.ResponseWriter, r *http.Request) {
	out := WatchList{Watches: []WatchInfo{}}
	if srv.Config == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Configured, out.ConfigPath = true, srv.ConfigPath
	counts, err := srv.Store.NotificationCounts(r.Context())
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	for _, wt := range srv.Config.Watches {
		info := WatchInfo{
			Name: wt.Name, Source: wt.Source, Category: wt.Category, Cities: wt.Cities,
			Postcodes: append([]string{}, wt.Postcodes...), MaxPrice: wt.MaxPrice, MinArea: wt.MinArea,
			MinBedrooms: wt.MinBedrooms, MaxFloodDepth: wt.MaxFloodDepth, ShowFlood: wt.UsesFlood(),
			MinSafety: wt.MinSafety, ShowArea: wt.UsesArea(),
			Notify: []ProviderRef{}, Notifications: map[string]int{},
		}
		for _, name := range wt.Notify {
			info.Notify = append(info.Notify, ProviderRef{Name: name, Type: srv.Config.Providers[name].Type})
		}
		for status, n := range counts[wt.Name] {
			info.Notifications[status] = n
		}
		if info.Initialized, err = srv.Store.WatchInitialized(r.Context(), wt.Name); err != nil {
			srv.internalError(w, r, err)
			return
		}
		out.Watches = append(out.Watches, info)
	}
	writeJSON(w, http.StatusOK, out)
}

// MatchRow is a listing that currently matches a watch. Baseline listings
// were known before the watch's first check.
type MatchRow struct {
	ListingRow
	Baseline     bool   `json:"baseline"`
	AppliedAt    string `json:"applied_at,omitempty"`
	LastNotified string `json:"last_notified_at,omitempty"`
}

// maxMatches caps GET /api/v1/watches/{name}/matches.
var maxMatches = 1000

func (srv Server) watchMatches(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wt, ok := srv.findWatch(r.PathValue("name"))
	if !ok {
		writeError(w, http.StatusNotFound, "unknown watch "+r.PathValue("name"))
		return
	}
	// Collect every city's matches first and cap after sorting, so the
	// cheapest matches are kept whatever city they are in.
	var found []model.Listing
	seen := map[string]bool{}
	for _, city := range wt.Cities {
		listings, err := srv.Store.Search(ctx, wt.Query(city))
		if err != nil {
			srv.internalError(w, r, err)
			return
		}
		for _, l := range listings {
			key := l.Source + "\x00" + l.ID
			if seen[key] || !wt.Accepts(l) {
				continue
			}
			_, active, err := srv.Store.ActiveGeneration(ctx, l.Source, l.ID)
			if err != nil {
				srv.internalError(w, r, err)
				return
			}
			if !active {
				continue
			}
			if wt.MaxFloodDepth != nil {
				// Cache only: the API never calls the flood services. An
				// unknown outlook passes, as in the monitor.
				if fk := model.FloodKey(l); fk != "" {
					risk, known, err := srv.Store.Flood(ctx, fk)
					if err != nil {
						srv.internalError(w, r, err)
						return
					}
					if !wt.AcceptsFlood(risk, known) {
						continue
					}
				}
			}
			if wt.MinSafety != nil {
				// Cache only, like flood: unknown areas pass.
				if ak := model.LocationKey(l); ak != "" {
					info, known, err := srv.Store.Area(ctx, ak)
					if err != nil {
						srv.internalError(w, r, err)
						return
					}
					if !wt.AcceptsArea(info, known) {
						continue
					}
				}
			}
			seen[key] = true
			found = append(found, l)
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Price < found[j].Price })
	total := len(found)
	if len(found) > maxMatches {
		found = found[:maxMatches]
	}
	items := make([]MatchRow, 0, len(found))
	for _, l := range found {
		row := MatchRow{ListingRow: ListingRow{Listing: l, HasDetails: l.HasDetails}}
		var err error
		if row.Baseline, err = srv.Store.WasBaselineRef(ctx, wt.Name, l.Source, l.ID); err == nil {
			if row.AppliedAt, err = srv.Store.AppliedAt(ctx, l.Source, l.ID); err == nil {
				row.LastNotified, err = srv.Store.LastNotified(ctx, wt.Name, l.Source, l.ID)
			}
		}
		if err != nil {
			srv.internalError(w, r, err)
			return
		}
		items = append(items, row)
	}
	writeJSON(w, http.StatusOK, WatchMatches{Watch: wt.Name, Items: items, Total: total, Truncated: total > len(items)})
}

// WatchMatches is the response of GET /api/v1/watches/{name}/matches: the
// cheapest matches first, at most 1000. Total counts all matches;
// Truncated is set when Items holds fewer than Total.
type WatchMatches struct {
	Watch     string     `json:"watch"`
	Items     []MatchRow `json:"items"`
	Total     int        `json:"total"`
	Truncated bool       `json:"truncated"`
}

func (srv Server) findWatch(name string) (monitor.Watch, bool) {
	if srv.Config == nil {
		return monitor.Watch{}, false
	}
	for _, wt := range srv.Config.Watches {
		if wt.Name == name {
			return wt, true
		}
	}
	return monitor.Watch{}, false
}

// NotificationPage is the response of GET /api/v1/notifications.
type NotificationPage struct {
	Items      []store.NotificationJob `json:"items"`
	Limit      int                     `json:"limit"`
	Offset     int                     `json:"offset"`
	NextOffset *int                    `json:"next_offset"`
}

func (srv Server) listNotifications(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	q := store.NotificationQuery{Watch: v.Get("watch"), Status: v.Get("status"), Limit: defaultLimit}
	switch q.Status {
	case "", "pending", "sending", "sent", "failed", "skipped":
	default:
		writeError(w, http.StatusBadRequest, "status must be pending, sending, sent, failed or skipped")
		return
	}
	var err error
	if q.Limit, q.Offset, err = paging(v.Get("limit"), v.Get("offset")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := q.Limit
	q.Limit++
	jobs, err := srv.Store.NotificationJobs(r.Context(), q)
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	page := NotificationPage{Items: []store.NotificationJob{}, Limit: limit, Offset: q.Offset}
	if len(jobs) > limit {
		jobs = jobs[:limit]
		next := q.Offset + limit
		page.NextOffset = &next
	}
	for _, j := range jobs {
		j.LastError = monitor.RedactURLs(j.LastError)
		page.Items = append(page.Items, j)
	}
	writeJSON(w, http.StatusOK, page)
}

// MonitorStatus is the response of GET /api/v1/monitor.
type MonitorStatus struct {
	Configured  bool            `json:"configured"`
	ConfigPath  string          `json:"config_path,omitempty"`
	Interval    string          `json:"interval,omitempty"`
	Watches     int             `json:"watches"`
	CheckLock   store.CheckLock `json:"check_lock"`
	HeartbeatAt string          `json:"heartbeat_at,omitempty"`
	// InProcess is set when this server runs the watch loop (serve --watch).
	InProcess *MonitorRun `json:"in_process,omitempty"`
	// Agent is set when this server hands automatic applications to
	// funda agent processes.
	Agent *store.AgentStatus `json:"agent,omitempty"`
}

func (srv Server) monitorStatus(w http.ResponseWriter, r *http.Request) {
	out := MonitorStatus{}
	if srv.Config != nil {
		out.Configured, out.ConfigPath = true, srv.ConfigPath
		out.Interval, out.Watches = srv.Config.Interval, len(srv.Config.Watches)
	}
	var err error
	if out.CheckLock, err = srv.Store.CurrentCheckLock(r.Context()); err != nil {
		srv.internalError(w, r, err)
		return
	}
	if srv.HeartbeatFile != "" {
		if b, err := os.ReadFile(srv.HeartbeatFile); err == nil {
			if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b))); err == nil {
				out.HeartbeatAt = t.UTC().Format(time.RFC3339)
			}
		}
	}
	if srv.Agents != nil {
		st, err := srv.Store.AgentStatus(r.Context())
		if err != nil {
			srv.internalError(w, r, err)
			return
		}
		out.Agent = &st
	}
	if srv.Monitor != nil {
		run := srv.Monitor()
		run.LastError = monitor.RedactURLs(run.LastError)
		out.InProcess = &run
	}
	writeJSON(w, http.StatusOK, out)
}
