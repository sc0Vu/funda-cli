package monitor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/apply"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"sigs.k8s.io/yaml"
)

type Config struct {
	Interval       string              `json:"interval"`
	NotifyExisting bool                `json:"notify_existing"`
	RefreshAfter   string              `json:"refresh_after"`
	EnrichLimit    int                 `json:"enrich_limit"`
	StatusRefresh  StatusRefresh       `json:"status_refresh"`
	Providers      map[string]Provider `json:"providers"`
	Watches        []Watch             `json:"watches"`
	// Apply holds the applicant's details for "funda apply"; optional.
	Apply *apply.Profile `json:"apply,omitempty"`
	// Agent hands watches' automatic applications to a "funda agent" on
	// another machine instead of opening Chrome here; optional.
	Agent *Agent `json:"agent,omitempty"`
	// StatusCheck records listing statuses for the market statistics in
	// more cities than the watches cover; optional.
	StatusCheck *StatusCheck `json:"status_check,omitempty"`
}

// StatusCheck is "funda stats build" run by the monitor: each cycle it
// checks up to Limit listing pages in Cities that are still listed and
// were not checked for OlderThan, never-checked first. One request per
// listing. It only sees listings a sync found: Funda syncs nationwide,
// city-scoped sources only the cities a watch syncs.
type StatusCheck struct {
	Cities []string `json:"cities"`
	// Source is a source key or "all" (default).
	Source string `json:"source,omitempty"`
	// Category is rent (default), buy, newbuild or all.
	Category string `json:"category,omitempty"`
	// Limit is the most listing pages per cycle; default 50.
	Limit int `json:"limit,omitempty"`
	// OlderThan skips listings checked more recently; default 24h.
	OlderThan string `json:"older_than,omitempty"`
}

// MinAge is OlderThan as a duration (validated by Load).
func (s StatusCheck) MinAge() time.Duration {
	d, _ := time.ParseDuration(s.OlderThan)
	return d
}

// Agent configures remote apply agents. TokenEnv names the environment
// variable holding the shared token the agent sends (Bearer).
type Agent struct {
	TokenEnv string `json:"token_env"`
	// OfflineAfter: alert once when automatic applications wait and no
	// agent has asked for work for this long. Default 30m.
	OfflineAfter string `json:"offline_after,omitempty"`
}
type StatusRefresh struct {
	Active           string `json:"active"`
	UnderOption      string `json:"under_option"`
	Unavailable      string `json:"unavailable"`
	SuspectedRemoved string `json:"suspected_removed"`
	Removed          string `json:"removed"`
	Unknown          string `json:"unknown"`
}

// DefaultStatusRefresh is the status_refresh used when the config leaves
// a field out.
func DefaultStatusRefresh() StatusRefresh {
	return StatusRefresh{Active: "30m", UnderOption: "2h", Unavailable: "24h", SuspectedRemoved: "30m", Removed: "168h", Unknown: "1h"}
}

func (r StatusRefresh) Interval(status string) time.Duration {
	value := r.Unknown
	switch status {
	case "active":
		value = r.Active
	case "under_option":
		value = r.UnderOption
	case "unavailable":
		value = r.Unavailable
	case "suspected_removed":
		value = r.SuspectedRemoved
	case "removed":
		value = r.Removed
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return time.Hour
	}
	return d
}

type Provider struct {
	Type        string   `json:"type"`
	TokenEnv    string   `json:"token_env,omitempty"`
	ChatIDEnv   string   `json:"chat_id_env,omitempty"`
	URLEnv      string   `json:"url_env,omitempty"`
	Host        string   `json:"host,omitempty"`
	Port        int      `json:"port,omitempty"`
	UsernameEnv string   `json:"username_env,omitempty"`
	PasswordEnv string   `json:"password_env,omitempty"`
	From        string   `json:"from,omitempty"`
	To          []string `json:"to,omitempty"`
}
type Watch struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	City   string `json:"city"`
	// Cities lists further cities for the same rule. Load merges City and
	// Cities into Cities (lower case, deduplicated); use Cities after Load.
	Cities []string `json:"cities,omitempty"`
	// Postcodes optionally narrows the watch to postcode areas within its
	// cities, e.g. ["3511", "3512AB", "1181-1189"]; empty means all.
	Postcodes   StringList `json:"postcodes,omitempty"`
	Category    string     `json:"category"`
	MaxPrice    float64    `json:"max_price"`
	MinArea     float64    `json:"min_area"`
	MinBedrooms int        `json:"min_bedrooms"`
	Notify      []string   `json:"notify"`
	// AutoApply sends an application to each new or reopened match without
	// the user clicking through the form, for sources that support it
	// (sources.AutoApplier). It uses apply's Chrome profile, where the user
	// is logged in to the site.
	AutoApply bool `json:"auto_apply,omitempty"`
	// MaxFloodDepth skips listings whose worst-case flood depth (LIWO or
	// overstroomik.nl, see FLOOD.md) exceeds this many meters; 0 keeps only
	// locations that stay dry. Unset means no flood filter. Listings whose
	// flood data cannot be fetched are kept.
	MaxFloodDepth *float64 `json:"max_flood_depth,omitempty"`
	// ShowFlood adds the flood outlook to this watch's alerts. It is on
	// whenever MaxFloodDepth is set.
	ShowFlood bool `json:"show_flood,omitempty"`
	// MinSafety skips listings whose Leefbaarometer safety class (1 to 9,
	// higher is safer; see AREA.md) is below this. Unset means no safety
	// filter. Listings whose area data cannot be fetched, or that have no
	// score, are kept.
	MinSafety *int `json:"min_safety,omitempty"`
	// ShowArea adds the area line (safety, livability, crime, neighbourhood
	// figures) to this watch's alerts. It is on whenever MinSafety is set.
	ShowArea bool `json:"show_area,omitempty"`
}

// UsesFlood reports whether the monitor looks up flood data for this
// watch's matches.
func (w Watch) UsesFlood() bool { return w.ShowFlood || w.MaxFloodDepth != nil }

// UsesArea reports whether the monitor looks up area data for this
// watch's matches.
func (w Watch) UsesArea() bool { return w.ShowArea || w.MinSafety != nil }

// StringList decodes a list whose items may be strings or numbers, so an
// unquoted YAML postcode such as 3513 is accepted as "3513".
type StringList []string

func (l *StringList) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("expected a list: %w", err)
	}
	out := make(StringList, 0, len(raw))
	for _, item := range raw {
		var s string
		if err := json.Unmarshal(item, &s); err == nil {
			out = append(out, s)
			continue
		}
		var n json.Number
		if err := json.Unmarshal(item, &n); err != nil {
			return fmt.Errorf("list item %s must be a string or number", item)
		}
		out = append(out, n.String())
	}
	*l = out
	return nil
}

// DefaultPath picks the config file used when --config is not given:
// $FUNDA_CONFIG if set, otherwise the first existing of monitor.json,
// monitor.yaml and monitor.yml in the current directory, otherwise
// monitor.json (so the "file not found" error names the usual file).
func DefaultPath() string {
	if p := os.Getenv("FUNDA_CONFIG"); p != "" {
		return p
	}
	for _, p := range []string{"monitor.json", "monitor.yaml", "monitor.yml"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "monitor.json"
}

// Load reads a monitor config. Files ending in .yaml or .yml are parsed as
// YAML; anything else as JSON. Both use the same field names.
func Load(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		if b, err = yaml.YAMLToJSON(b); err != nil {
			return c, fmt.Errorf("parse config: %w", err)
		}
	}
	if err = json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("parse config: %w", err)
	}
	if c.Interval == "" {
		c.Interval = "10m"
	}
	if c.RefreshAfter == "" {
		c.RefreshAfter = "30m"
	}
	def := DefaultStatusRefresh()
	for _, f := range []struct {
		v *string
		d string
	}{
		{&c.StatusRefresh.Active, def.Active}, {&c.StatusRefresh.UnderOption, def.UnderOption},
		{&c.StatusRefresh.Unavailable, def.Unavailable}, {&c.StatusRefresh.SuspectedRemoved, def.SuspectedRemoved},
		{&c.StatusRefresh.Removed, def.Removed}, {&c.StatusRefresh.Unknown, def.Unknown},
	} {
		if *f.v == "" {
			*f.v = f.d
		}
	}
	for _, value := range []string{c.StatusRefresh.Active, c.StatusRefresh.UnderOption, c.StatusRefresh.Unavailable, c.StatusRefresh.SuspectedRemoved, c.StatusRefresh.Removed, c.StatusRefresh.Unknown} {
		d, e := time.ParseDuration(value)
		if e != nil || d <= 0 {
			return c, fmt.Errorf("invalid status_refresh interval %q", value)
		}
	}
	if c.EnrichLimit <= 0 {
		c.EnrichLimit = 50
	}
	if sc := c.StatusCheck; sc != nil {
		var cities []string
		seen := map[string]bool{}
		for _, city := range sc.Cities {
			if city = strings.ToLower(strings.TrimSpace(city)); city != "" && !seen[city] {
				seen[city] = true
				cities = append(cities, city)
			}
		}
		if len(cities) == 0 {
			return c, fmt.Errorf("status_check: cities is required")
		}
		sc.Cities = cities
		if sc.Source = strings.ToLower(strings.TrimSpace(sc.Source)); sc.Source == "" {
			sc.Source = "all"
		}
		if sc.Source != "all" {
			if _, err := sources.Get(sc.Source); err != nil {
				return c, fmt.Errorf("status_check: %w", err)
			}
		}
		switch sc.Category = strings.ToLower(strings.TrimSpace(sc.Category)); sc.Category {
		case "":
			sc.Category = "rent"
		case "rent", "buy", "newbuild", "all":
		default:
			return c, fmt.Errorf("status_check: category must be rent, buy, newbuild or all")
		}
		if sc.Limit < 0 {
			return c, fmt.Errorf("status_check: limit must be 0 or more")
		}
		if sc.Limit == 0 {
			sc.Limit = 50
		}
		if sc.OlderThan == "" {
			sc.OlderThan = "24h"
		}
		if d, err := time.ParseDuration(sc.OlderThan); err != nil || d <= 0 {
			return c, fmt.Errorf("status_check: invalid older_than %q", sc.OlderThan)
		}
	}
	if d, err := time.ParseDuration(c.Interval); err != nil {
		return c, fmt.Errorf("interval: %w", err)
	} else if d <= 0 {
		return c, fmt.Errorf("interval must be positive, got %q", c.Interval)
	}
	if d, err := time.ParseDuration(c.RefreshAfter); err != nil {
		return c, fmt.Errorf("refresh_after: %w", err)
	} else if d <= 0 {
		return c, fmt.Errorf("refresh_after must be positive, got %q", c.RefreshAfter)
	}
	names := map[string]bool{}
	for i, w := range c.Watches {
		if w.Name == "" || names[w.Name] {
			return c, fmt.Errorf("watch names must be nonempty and unique")
		}
		names[w.Name] = true
		cities := []string{}
		seen := map[string]bool{}
		for _, city := range append([]string{w.City}, w.Cities...) {
			city = strings.ToLower(strings.TrimSpace(city))
			if city != "" && !seen[city] {
				seen[city] = true
				cities = append(cities, city)
			}
		}
		if len(cities) == 0 {
			return c, fmt.Errorf("watch %s: city or cities is required", w.Name)
		}
		c.Watches[i].Cities = cities
		src, err := sources.Get(w.Source)
		if err != nil {
			return c, fmt.Errorf("watch %s: %w", w.Name, err)
		}
		if w.Category != "rent" && w.Category != "buy" && w.Category != "newbuild" {
			return c, fmt.Errorf("watch %s: category must be rent, buy or newbuild", w.Name)
		}
		if !sources.Supports(src, w.Category) {
			return c, fmt.Errorf("watch %s: %s supports %s only", w.Name, src.Key(), strings.Join(src.Categories(), ", "))
		}
		if _, ok := src.(sources.AutoApplier); w.AutoApply && !ok {
			return c, fmt.Errorf("watch %s: auto_apply is not supported for %s", w.Name, src.Key())
		}
		if w.MaxPrice < 0 || w.MinArea < 0 || w.MinBedrooms < 0 {
			return c, fmt.Errorf("watch %s: negative filters", w.Name)
		}
		if w.MaxFloodDepth != nil && *w.MaxFloodDepth < 0 {
			return c, fmt.Errorf("watch %s: max_flood_depth must be 0 or more meters", w.Name)
		}
		if w.MinSafety != nil && (*w.MinSafety < 1 || *w.MinSafety > 9) {
			return c, fmt.Errorf("watch %s: min_safety must be 1 to 9", w.Name)
		}
		if len(w.Postcodes) > 0 {
			codes, err := model.ParsePostcodes(strings.Join(w.Postcodes, ","))
			if err != nil {
				return c, fmt.Errorf("watch %s: %w", w.Name, err)
			}
			if len(codes) == 0 {
				return c, fmt.Errorf("watch %s: postcodes must not be blank", w.Name)
			}
			c.Watches[i].Postcodes = codes
		}
		for _, n := range w.Notify {
			if _, ok := c.Providers[n]; !ok {
				return c, fmt.Errorf("watch %s: unknown provider %s", w.Name, n)
			}
		}
	}
	if c.Apply != nil {
		if err := c.Apply.Validate(); err != nil {
			return c, err
		}
	}
	if c.Agent != nil {
		if strings.TrimSpace(c.Agent.TokenEnv) == "" {
			return c, fmt.Errorf("agent: token_env is required")
		}
		if c.Agent.OfflineAfter == "" {
			c.Agent.OfflineAfter = "30m"
		}
		if d, err := time.ParseDuration(c.Agent.OfflineAfter); err != nil || d <= 0 {
			return c, fmt.Errorf("agent: offline_after must be a positive duration such as 30m, got %q", c.Agent.OfflineAfter)
		}
	}
	for n, p := range c.Providers {
		if p.Type != "telegram" && p.Type != "webhook" && p.Type != "smtp" {
			return c, fmt.Errorf("provider %s: unsupported type %s", n, p.Type)
		}
		if p.Type == "smtp" {
			if p.Host == "" || (p.Port != 465 && p.Port != 587) || p.From == "" || len(p.To) == 0 {
				return c, fmt.Errorf("provider %s: SMTP requires host, port (465 or 587), from and to", n)
			}
		}
	}
	return c, nil
}

// AgentToken returns the agent token from the environment, or "" when no
// agent is configured or the variable is empty.
func (c Config) AgentToken() string {
	if c.Agent == nil {
		return ""
	}
	return os.Getenv(c.Agent.TokenEnv)
}
