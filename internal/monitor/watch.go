package monitor

import (
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/store"
)

// Query is the store search for this watch's listings in one of its cities.
// Only fetched listings are returned: filters need details.
func (w Watch) Query(city string) store.SearchQuery {
	return store.SearchQuery{
		Source:      w.Source,
		City:        city,
		Postcodes:   w.Postcodes,
		Category:    w.Category,
		MaxPrice:    w.MaxPrice,
		MinArea:     w.MinArea,
		MinBedrooms: w.MinBedrooms,
		Fetched:     true,
		Limit:       100000,
	}
}

// Accepts reports whether a listing from Query passes the filters the
// search cannot express: a known price, and a known area when the watch
// sets a minimum.
func (w Watch) Accepts(l model.Listing) bool {
	if l.Price <= 0 {
		return false
	}
	if w.MinArea > 0 && l.LivingArea <= 0 {
		return false
	}
	return l.Bedrooms >= w.MinBedrooms
}

// AcceptsFlood reports whether a listing's flood outlook passes the
// watch's max_flood_depth. Unknown outlooks (lookup failed, or the
// location could not be placed) pass, so a service outage never hides a
// match.
func (w Watch) AcceptsFlood(r model.FloodRisk, known bool) bool {
	if w.MaxFloodDepth == nil || !known || !r.Found {
		return true
	}
	return r.MaxDepth <= *w.MaxFloodDepth
}
