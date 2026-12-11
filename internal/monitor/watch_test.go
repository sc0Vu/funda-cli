package monitor

import (
	"testing"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestWatchQueryAndAccepts(t *testing.T) {
	w := Watch{Name: "w", Source: "funda", Category: "rent", Postcodes: StringList{"3511"}, MaxPrice: 2000, MinArea: 40, MinBedrooms: 2}
	q := w.Query("utrecht")
	if q.Source != "funda" || q.City != "utrecht" || q.Category != "rent" || q.MaxPrice != 2000 || q.MinArea != 40 ||
		q.MinBedrooms != 2 || !q.Fetched || len(q.Postcodes) != 1 {
		t.Fatalf("query: %+v", q)
	}
	for _, c := range []struct {
		l    model.Listing
		want bool
	}{
		{model.Listing{Price: 1500, LivingArea: 50, Bedrooms: 2}, true},
		{model.Listing{Price: 0, LivingArea: 50, Bedrooms: 2}, false},
		{model.Listing{Price: 1500, LivingArea: 0, Bedrooms: 2}, false},
		{model.Listing{Price: 1500, LivingArea: 50, Bedrooms: 1}, false},
	} {
		if got := w.Accepts(c.l); got != c.want {
			t.Errorf("%+v: got %v", c.l, got)
		}
	}
	// Without a minimum area, an unknown area is fine.
	if !(Watch{}).Accepts(model.Listing{Price: 1}) {
		t.Error("unknown area should pass without min_area")
	}
}
