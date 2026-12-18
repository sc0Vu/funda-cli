package model

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// FloodClasses names LIWO's five flood probability classes, most likely
// first. FloodRisk.Depths follows this order.
var FloodClasses = []string{"high", "medium", "low", "very low", "extremely low"}

// FloodRisk is the flood outlook for a location: the maximum water depth
// in meters if the flood defences fail. See FLOOD.md.
type FloodRisk struct {
	// Key identifies the location in the flood cache; see FloodKey.
	Key string `json:"key"`
	// Source is the service that answered: "liwo" or "overstroomik".
	Source string `json:"source"`
	// Found is false when no service could place the location.
	Found     bool    `json:"found"`
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`
	// MaxDepth is the worst-case depth in meters; 0 means dry.
	MaxDepth float64 `json:"max_depth"`
	// Depths holds the depth per probability class (FloodClasses), from
	// LIWO only; overstroomik gives MaxDepth alone.
	Depths    []float64 `json:"depths,omitempty"`
	CheckedAt string    `json:"checked_at"`
}

// Class returns the most likely probability class in which the location
// floods, or "" when it stays dry or only MaxDepth is known.
func (r FloodRisk) Class() string {
	for i, d := range r.Depths {
		if d > 0 && i < len(FloodClasses) {
			return FloodClasses[i]
		}
	}
	return ""
}

// Summary renders the risk on one line, e.g. "up to 0.6 m (first floods at
// extremely low probability)" or "stays dry".
func (r FloodRisk) Summary() string {
	if !r.Found {
		return "unknown (location not found)"
	}
	if r.MaxDepth <= 0 {
		return "stays dry, even if flood defences fail"
	}
	s := "up to " + FormatDepth(r.MaxDepth) + " if flood defences fail"
	if c := r.Class(); c != "" {
		s += " (" + c + " probability)"
	}
	return s
}

// FormatDepth renders meters with one decimal, at least 0.1 m.
func FormatDepth(m float64) string {
	if m > 0 && m < 0.1 {
		m = 0.1
	}
	return strconv.FormatFloat(m, 'f', 1, 64) + " m"
}

var fullPostcodeRE = regexp.MustCompile(`^[1-9][0-9]{3}[A-Z]{2}$`)

// IsFullPostcode reports whether v, normalized, is a complete postcode
// such as 3511AB.
func IsFullPostcode(v string) bool { return fullPostcodeRE.MatchString(NormalizePostcode(v)) }

// FloodKey is the flood cache key for a listing: its postcode when known,
// so listings in one postcode share one lookup; otherwise its coordinates
// or its address. It is "" when the listing has none of these.
func FloodKey(l Listing) string {
	if pc := NormalizePostcode(l.PostalCode); IsFullPostcode(pc) {
		return "pc:" + pc
	}
	if l.Latitude != 0 || l.Longitude != 0 {
		return fmt.Sprintf("ll:%.4f,%.4f", l.Latitude, l.Longitude)
	}
	if a := strings.TrimSpace(l.Address); a != "" {
		return "q:" + strings.ToLower(strings.TrimSpace(a+", "+l.City))
	}
	return ""
}
