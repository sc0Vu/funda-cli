package model

import (
	"fmt"
	"math"
	"strings"
)

// AreaInfo describes the surroundings of a location: Leefbaarometer
// scores for the 100 m grid cell around it, and CBS figures and police
// registered crime for its neighbourhood (buurt). See AREA.md.
type AreaInfo struct {
	// Key identifies the location in the area cache; see LocationKey.
	Key string `json:"key"`
	// Found is false when the location could not be placed.
	Found     bool    `json:"found"`
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`

	// Leefbaarometer classes for the grid cell, 1 to 9, higher is better;
	// 0 when unknown. Livability is the overall score (1 very poor to 9
	// excellent); the others compare one dimension with the national
	// average (5 is about average).
	LivabilityYear int    `json:"livability_year,omitempty"`
	GridCode       string `json:"grid_code,omitempty"`
	Livability     int    `json:"livability,omitempty"`
	Safety         int    `json:"safety,omitempty"`
	Physical       int    `json:"physical,omitempty"`
	Social         int    `json:"social,omitempty"`
	Amenities      int    `json:"amenities,omitempty"`
	Housing        int    `json:"housing,omitempty"`

	// Neighbourhood (CBS buurt) the location lies in.
	BuurtCode    string `json:"buurt_code,omitempty"`
	BuurtName    string `json:"buurt_name,omitempty"`
	Municipality string `json:"municipality,omitempty"`
	// CBS key figures of the neighbourhood; zero when CBS does not publish
	// them (small neighbourhoods are suppressed for privacy).
	FiguresYear int `json:"figures_year,omitempty"`
	Residents   int `json:"residents,omitempty"`
	// AvgWOZ is the average WOZ (tax) value of homes, in euros.
	AvgWOZ float64 `json:"avg_woz,omitempty"`
	// RentedPct is the share of homes that are rented, in percent.
	RentedPct float64 `json:"rented_pct,omitempty"`

	// Police registered crime in the neighbourhood over the 12 most recent
	// months published (CrimeFrom to CrimeTo, "2025-12" to "2026-11").
	CrimeFrom  string `json:"crime_from,omitempty"`
	CrimeTo    string `json:"crime_to,omitempty"`
	Crimes     int    `json:"crimes"`
	Burglaries int    `json:"burglaries"`

	CheckedAt string `json:"checked_at"`
}

// CrimesPer1000 is registered crime per 1,000 residents a year, or 0 when
// the population or the crime period is unknown.
func (a AreaInfo) CrimesPer1000() float64 {
	if a.Residents <= 0 || a.CrimeTo == "" {
		return 0
	}
	return math.Round(float64(a.Crimes)/float64(a.Residents)*1000*10) / 10
}

var livabilityLabels = []string{"very poor", "poor", "insufficient", "weak", "sufficient", "more than sufficient", "good", "very good", "excellent"}

// LivabilityLabel names a Leefbaarometer overall class (1 to 9).
func LivabilityLabel(class int) string {
	if class < 1 || class > len(livabilityLabels) {
		return "unknown"
	}
	return livabilityLabels[class-1]
}

// DimensionLabel describes a Leefbaarometer dimension class (1 to 9)
// against the national average.
func DimensionLabel(class int) string {
	switch {
	case class < 1 || class > 9:
		return "unknown"
	case class <= 2:
		return "well below average"
	case class <= 4:
		return "below average"
	case class == 5:
		return "average"
	case class <= 7:
		return "above average"
	}
	return "well above average"
}

// Summary renders the area on one line, e.g. "safety 2/9 (well below
// average) · livability 9/9 (excellent) · 21.5 crimes per 1,000 residents
// a year, 2 burglaries · avg WOZ €589k · 75% rented".
func (a AreaInfo) Summary() string {
	if !a.Found {
		return "unknown (location not found)"
	}
	var parts []string
	if a.Safety > 0 {
		parts = append(parts, fmt.Sprintf("safety %d/9 (%s)", a.Safety, DimensionLabel(a.Safety)))
	}
	if a.Livability > 0 {
		parts = append(parts, fmt.Sprintf("livability %d/9 (%s)", a.Livability, LivabilityLabel(a.Livability)))
	}
	if a.CrimeTo != "" {
		crime := fmt.Sprintf("%d crimes", a.Crimes)
		if per := a.CrimesPer1000(); per > 0 {
			crime = fmt.Sprintf("%s crimes per 1,000 residents", trimFloat(per))
		}
		parts = append(parts, fmt.Sprintf("%s a year, %s", crime, Burglaries(a.Burglaries)))
	}
	if a.AvgWOZ > 0 {
		parts = append(parts, fmt.Sprintf("avg WOZ €%.0fk", a.AvgWOZ/1000))
	}
	if a.RentedPct > 0 {
		parts = append(parts, fmt.Sprintf("%.0f%% rented", a.RentedPct))
	}
	if len(parts) == 0 {
		return "no area data for this location"
	}
	return strings.Join(parts, " · ")
}

func trimFloat(v float64) string {
	s := fmt.Sprintf("%.1f", v)
	return strings.TrimSuffix(s, ".0")
}

// Burglaries formats a home burglary count: "1 burglary", "3 burglaries".
func Burglaries(n int) string {
	if n == 1 {
		return "1 burglary"
	}
	return fmt.Sprintf("%d burglaries", n)
}

// LocationKey is the cache key for a listing's location: its postcode when
// known, so listings in one postcode share one lookup; otherwise its
// coordinates or its address. It is "" when the listing has none of these.
func LocationKey(l Listing) string { return FloodKey(l) }
