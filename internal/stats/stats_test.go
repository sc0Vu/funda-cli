package stats

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/store"
)

// row is a Funda rent listing in utrecht (Funda syncs nationwide, so all
// its cities share one sync history).
func row(first, last string) store.StatRow {
	return store.StatRow{Source: "funda", Category: "rent", City: "utrecht", FirstSeen: first + "T10:00:00Z", LastSeen: last + "T10:00:00Z", Parsed: true}
}

func TestComputeDaily(t *testing.T) {
	rows := []store.StatRow{
		row("2026-12-01", "2026-12-05"), // baseline listing, still listed at the last sync
		row("2026-12-01", "2026-12-02"), // baseline listing, gone after 12-02
		row("2026-12-01", "2026-12-05"),
		row("2026-12-03", "2026-12-05"), // new on 12-03
		row("2026-12-04", "2026-12-04"), // new on 12-04, gone after it
	}
	rows[3].Price, rows[3].LivingArea = 1500, 50
	rows[4].Price = 2000
	rep, err := Compute(rows, Filter{By: "day", From: date("2026-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, p := range rep.Periods {
		got += fmt.Sprintf("%s %d/%d/%d/%d %.0f %.0f\n", p.Period, p.OnMarket, p.New, p.Left, p.SyncDays, p.MedianPrice, p.MedianPricePerM2)
	}
	want := `2026-12-01 3/0/0/1 0 0
2026-12-02 3/0/1/0 0 0
2026-12-03 3/1/0/1 1500 30
2026-12-04 4/1/1/1 2000 0
2026-12-05 3/0/0/0 0 0
`
	if got != want {
		t.Fatalf("periods:\n%s\nwant:\n%s", got, want)
	}
	if rep.DataFrom != "2026-12-01" || rep.DataTo != "2026-12-05" || rep.Listings != 5 {
		t.Fatalf("report: %+v", rep)
	}
}

// A few stray listings before the first full sync do not make that full
// sync's listings "new".
func TestComputeBaselineSkipsStrays(t *testing.T) {
	rows := []store.StatRow{row("2026-09-01", "2026-12-10")}
	for i := 0; i < 20; i++ {
		rows = append(rows, row("2026-10-16", "2026-12-10"))
	}
	rows = append(rows, row("2026-11-20", "2026-12-10"))
	rep, err := Compute(rows, Filter{By: "month", From: date("2026-09-01")})
	if err != nil {
		t.Fatal(err)
	}
	if rep.DataFrom != "2026-10-16" || rep.Periods[0].Period != "2026-10" {
		t.Fatalf("data starts %s, first period %s", rep.DataFrom, rep.Periods[0].Period)
	}
	if p := rep.Periods[0]; p.New != 0 || p.OnMarket != 21 {
		t.Fatalf("october: %+v", p)
	}
	if p := rep.Periods[1]; p.New != 1 || p.OnMarket != 22 {
		t.Fatalf("november: %+v", p)
	}
}

// City-scoped sources keep one sync history per city: a city synced for
// the first time later is a baseline there, not new listings.
func TestComputeCityScopedBaseline(t *testing.T) {
	var rows []store.StatRow
	for i := 0; i < 5; i++ {
		rows = append(rows, store.StatRow{Source: "mvgm", Category: "rent", City: "utrecht", FirstSeen: "2026-11-01T00:00:00Z", LastSeen: "2026-12-01T00:00:00Z"})
		rows = append(rows, store.StatRow{Source: "mvgm", Category: "rent", City: "breda", FirstSeen: "2026-11-20T00:00:00Z", LastSeen: "2026-12-01T00:00:00Z"})
	}
	rep, err := Compute(rows, Filter{By: "year"})
	if err != nil {
		t.Fatal(err)
	}
	if p := rep.Periods[0]; p.New != 0 || p.OnMarket != 10 || p.Left != 0 {
		t.Fatalf("2026: %+v", p)
	}
}

func TestComputeRemovedAndPostcodes(t *testing.T) {
	rows := []store.StatRow{row("2026-12-01", "2026-12-03"), row("2026-12-01", "2026-12-03"), row("2026-12-01", "2026-12-03")}
	rows[0].RemovedAt = "2026-12-02T08:00:00Z" // confirmed removed before its last sitemap sighting
	rows[0].PostalCode = "3511AB"
	rows[1].PostalCode = "1011AA"
	rep, err := Compute(rows, Filter{By: "day", Postcodes: []string{"35"}})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Listings != 1 {
		t.Fatalf("postcode filter kept %d listings", rep.Listings)
	}
	got := ""
	for _, p := range rep.Periods {
		got += fmt.Sprintf("%s:%d/%d ", p.Period, p.OnMarket, p.Left)
	}
	if got != "2026-12-01:1/0 2026-12-02:1/1 2026-12-03:0/0 " {
		t.Fatalf("periods: %s", got)
	}
}

func TestParseFilter(t *testing.T) {
	f, err := ParseFilter("", "huur", " Utrecht, amstelveen ", "35, 1181-1189", "month", "2026-11", "2026-12")
	if err != nil {
		t.Fatal(err)
	}
	if f.Source != "all" || f.Category != "rent" || fmt.Sprint(f.Cities) != "[utrecht amstelveen]" || fmt.Sprint(f.Postcodes) != "[35 1181-1189]" ||
		f.By != "month" || !f.From.Equal(date("2026-11-01")) || !f.To.Equal(date("2026-12-31")) {
		t.Fatalf("filter: %+v", f)
	}
	for _, bad := range [][7]string{
		{"nope", "", "", "", "", "", ""}, {"", "castle", "", "", "", "", ""}, {"", "", "", "x", "", "", ""},
		{"", "", "", "", "week", "", ""}, {"", "", "", "", "", "12/2026", ""}, {"", "", "", "", "", "2026-12", "2026-11"},
	} {
		if _, err := ParseFilter(bad[0], bad[1], bad[2], bad[3], bad[4], bad[5], bad[6]); err == nil {
			t.Errorf("ParseFilter%v: no error", bad)
		}
	}
}

func TestComputeEmpty(t *testing.T) {
	rep, err := Compute(nil, Filter{})
	if err != nil || len(rep.Periods) != 0 || rep.By != "day" {
		t.Fatalf("%+v %v", rep, err)
	}
}

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func ev(status, d string) store.StatusEvent {
	return store.StatusEvent{Status: status, ObservedAt: d + "T12:00:00Z"}
}

func TestComputeStatuses(t *testing.T) {
	rows := []store.StatRow{
		row("2026-12-01", "2026-12-06"), // baseline, never checked
		row("2026-12-01", "2026-12-06"), // baseline, available, under option 12-04
		row("2026-12-03", "2026-12-06"), // new 12-03, available 12-03, rented 12-05
		row("2026-12-03", "2026-12-06"), // new 12-03, first checked under option 12-04
	}
	rows[1].Events = []store.StatusEvent{ev("active", "2026-12-02"), ev("under_option", "2026-12-04")}
	rows[2].Events = []store.StatusEvent{ev("active", "2026-12-03"), ev("unavailable", "2026-12-05")}
	rows[3].Events = []store.StatusEvent{ev("under_option", "2026-12-04"), ev("unknown", "2026-12-05")}
	rep, err := Compute(rows, Filter{By: "day", From: date("2026-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, p := range rep.Periods {
		got += fmt.Sprintf("%s %d %d/%d/%d/%d taken %d timed %d %.0f\n", p.Period, p.OnMarket, p.Available, p.UnderOption, p.RentedOrSold, p.Unknown, p.Taken, p.TakenTimed, p.MedianDaysToTaken)
	}
	want := `2026-12-01 2 1/0/0/1 taken 0 timed 0 0
2026-12-02 2 1/0/0/1 taken 0 timed 0 0
2026-12-03 4 2/0/0/2 taken 0 timed 0 0
2026-12-04 4 1/2/0/1 taken 1 timed 0 0
2026-12-05 4 0/2/1/1 taken 1 timed 1 2
2026-12-06 4 0/2/1/1 taken 0 timed 0 0
`
	if got != want {
		t.Fatalf("periods:\n%s\nwant:\n%s", got, want)
	}
	if rep.StatusKnown != 3 {
		t.Fatalf("status known = %d, want 3", rep.StatusKnown)
	}
}

// A listing last seen available that then leaves counts as taken (gone);
// periods before the status history get no status counts; a price from a
// page that was not the listing stays out of the medians.
func TestComputeGoneSinceAndParsed(t *testing.T) {
	rows := []store.StatRow{
		row("2026-12-01", "2026-12-06"), // baseline
		row("2026-12-01", "2026-12-06"),
		row("2026-12-02", "2026-12-04"), // new, available 12-03, gone after 12-04
		row("2026-12-02", "2026-12-06"), // new, unparsed page price
	}
	rows[2].Events = []store.StatusEvent{ev("active", "2026-12-03")}
	rows[3].Price = 500
	rows[3].Parsed = false
	rep, err := Compute(rows, Filter{By: "day", From: date("2026-12-01"), StatusSince: date("2026-12-03")})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, p := range rep.Periods {
		got += fmt.Sprintf("%s %v avail %d unknown %d taken %d gone %d days %.0f priced %d\n", p.Period, p.StatusTracked, p.Available, p.Unknown, p.Taken, p.TakenGone, p.MedianDaysToTaken, p.Priced)
	}
	want := `2026-12-01 false avail 0 unknown 0 taken 0 gone 0 days 0 priced 0
2026-12-02 false avail 0 unknown 0 taken 0 gone 0 days 0 priced 0
2026-12-03 true avail 1 unknown 3 taken 0 gone 0 days 0 priced 0
2026-12-04 true avail 0 unknown 3 taken 1 gone 1 days 2 priced 0
2026-12-05 true avail 0 unknown 3 taken 0 gone 0 days 0 priced 0
2026-12-06 true avail 0 unknown 3 taken 0 gone 0 days 0 priced 0
`
	if got != want {
		t.Fatalf("periods:\n%s\nwant:\n%s", got, want)
	}
	if rep.StatusSince != "2026-12-03" {
		t.Fatalf("status since = %q", rep.StatusSince)
	}
}

// Price cuts, how long the asking price held, listed prices, rental costs,
// how listings left, and listings back on the market.
func TestComputeMarketColumns(t *testing.T) {
	rows := []store.StatRow{
		row("2026-12-01", "2026-12-06"), // baseline
		row("2026-12-01", "2026-12-06"),
		row("2026-12-02", "2026-12-06"), // new, cut 12-04 by 10%, then 5% 12-05
		row("2026-12-02", "2026-12-03"), // new, under option 12-03, then gone
		row("2026-12-02", "2026-12-04"), // new, available, then gone
		row("2026-12-02", "2026-12-04"), // new, never checked, gone
		row("2026-12-02", "2026-12-06"), // new, under option, available again 12-05
		row("2026-12-02", "2026-12-06"), // new, removed 12-03, available again 12-05
	}
	rows[2].Price, rows[2].ServiceCost, rows[2].Deposit, rows[2].RequiredIncome = 1800, 100, 3600, 64800
	rows[2].Drops = []store.PriceDrop{{From: 2000, To: 1800, RecordedAt: "2026-12-04 08:00:00"}, {From: 1800, To: 1710, RecordedAt: "2026-12-05 08:00:00"},
		{From: 1710, To: 500, RecordedAt: "2026-12-05 09:00:00"}} // a parse error, not a cut
	rows[5].Drops = []store.PriceDrop{{From: 1700, To: 1600, RecordedAt: "2026-12-04 08:00:00"}}
	rows[5].Parsed = false // its page was not the listing
	rows[3].Events = []store.StatusEvent{ev("active", "2026-12-02"), ev("under_option", "2026-12-03")}
	rows[4].Events = []store.StatusEvent{ev("active", "2026-12-03")}
	rows[6].Events = []store.StatusEvent{ev("under_option", "2026-12-03"), ev("active", "2026-12-05")}
	rows[7].Events = []store.StatusEvent{ev("active", "2026-12-02"), ev("removed", "2026-12-03"), ev("active", "2026-12-05")}
	rep, err := Compute(rows, Filter{By: "day", From: date("2026-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, p := range rep.Periods {
		got += fmt.Sprintf("%s left %d=%d/%d/%d back %d/%d cuts %d %.1f%% timed %d %.0f listed %.0f rent %.0f/%.0f/%.0f\n", p.Period,
			p.Left, p.LeftTaken, p.LeftAvailable, p.LeftUnchecked, p.Reopened, p.Relisted,
			p.PriceCuts, p.MedianPriceCutPct, p.CutTimed, p.MedianDaysToCut, p.MedianPriceListed,
			p.MedianServiceCost, p.MedianDeposit, p.MedianRequiredIncome)
	}
	want := `2026-12-01 left 0=0/0/0 back 0/0 cuts 0 0.0% timed 0 0 listed 0 rent 0/0/0
2026-12-02 left 0=0/0/0 back 0/0 cuts 0 0.0% timed 0 0 listed 1800 rent 100/3600/64800
2026-12-03 left 1=1/0/0 back 0/0 cuts 0 0.0% timed 0 0 listed 1800 rent 0/0/0
2026-12-04 left 2=0/1/1 back 0/0 cuts 1 10.0% timed 1 2 listed 1800 rent 0/0/0
2026-12-05 left 0=0/0/0 back 1/1 cuts 1 5.0% timed 0 0 listed 1800 rent 0/0/0
2026-12-06 left 0=0/0/0 back 0/0 cuts 0 0.0% timed 0 0 listed 1800 rent 0/0/0
`
	if got != want {
		t.Fatalf("periods:\n%s\nwant:\n%s", got, want)
	}
}

// Months of supply: available listings at the end over the monthly rate
// of taken ones.
func TestComputeMonthsOfSupply(t *testing.T) {
	var rows []store.StatRow
	for i := 0; i < 10; i++ {
		r := row("2026-11-01", "2026-12-31")
		r.Events = []store.StatusEvent{ev("active", "2026-11-01")}
		if i < 2 {
			r.Events = append(r.Events, ev("under_option", "2026-12-10"))
		}
		rows = append(rows, r)
	}
	rep, err := Compute(rows, Filter{By: "month", From: date("2026-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	p := rep.Periods[0]
	// 8 available, 2 taken in 31 days: 8 / (2/31*30.44) = 4.07 months.
	if p.Taken != 2 || p.Available != 8 || p.MonthsOfSupply != 4.1 {
		t.Fatalf("december: taken %d available %d months %.2f", p.Taken, p.Available, p.MonthsOfSupply)
	}
}

func TestComputeSegments(t *testing.T) {
	rows := []store.StatRow{row("2026-12-01", "2026-12-06")} // baseline, no details
	rows[0].Parsed = false
	add := func(price, area float64, beds int, energy, pc string, taken bool) {
		r := row("2026-12-02", "2026-12-06")
		r.Price, r.LivingArea, r.Bedrooms, r.EnergyLabel, r.PostalCode = price, area, beds, energy, pc
		r.Events = []store.StatusEvent{ev("active", "2026-12-02")}
		if taken {
			r.Events = append(r.Events, ev("under_option", "2026-12-05"))
		}
		rows = append(rows, r)
	}
	add(900, 35, 1, "A+++", "3511AB", true)
	add(1200, 55, 2, "C", "3511CD", false)
	add(1300, 65, 2, "A2", "3512EF", true)
	add(2600, 120, 5, "", "3512GH", false)
	rows[2].Drops = []store.PriceDrop{{From: 1300, To: 1200, RecordedAt: "2026-12-04 08:00:00"}}
	segs := func(by string) string {
		rep, err := Compute(rows, Filter{By: "month", Category: "rent", Segment: by})
		if err != nil {
			t.Fatal(err)
		}
		if rep.SegmentBy != by {
			t.Fatalf("segment_by %q", rep.SegmentBy)
		}
		var out []string
		for _, s := range rep.Segments {
			out = append(out, fmt.Sprintf("%s:%d/%d/%.0f/%d", s.Segment, s.Listings, s.Taken, s.MedianDaysToTaken, s.PriceCut))
		}
		return strings.Join(out, " ")
	}
	for by, want := range map[string]string{
		"price":    "< €1,000:1/1/3/0 €1,000–1,500:2/1/3/1 ≥ €2,500:1/0/0/0 unknown:1/0/0/0",
		"area":     "< 40 m²:1/1/3/0 40–60 m²:1/0/0/1 60–80 m²:1/1/3/0 100–150 m²:1/0/0/0 unknown:1/0/0/0",
		"bedrooms": "1:1/1/3/0 2:2/1/3/1 5+:1/0/0/0 unknown:1/0/0/0",
		"energy":   "A:2/2/3/0 C:1/0/0/1 unknown:2/0/0/0",
		"postcode": "3511:2/1/3/1 3512:2/1/3/0 unknown:1/0/0/0",
	} {
		if got := segs(by); got != want {
			t.Errorf("%s:\n got %s\nwant %s", by, got, want)
		}
	}
	if _, err := ParseSegment("price", "all"); err == nil {
		t.Error("price segment without a category accepted")
	}
	if _, err := ParseSegment("colour", "rent"); err == nil {
		t.Error("unknown segment accepted")
	}
	if s, err := ParseSegment("", "all"); s != "" || err != nil {
		t.Errorf("no segment: %q %v", s, err)
	}
}

// Without taken listings there is no months of supply; status changes
// before the status history are not counted as reopened or relisted.
func TestComputeSupplyAndBackBeforeHistory(t *testing.T) {
	rows := []store.StatRow{row("2026-12-01", "2026-12-06"), row("2026-12-01", "2026-12-06")}
	rows[0].Events = []store.StatusEvent{ev("active", "2026-12-01")}
	rows[1].Events = []store.StatusEvent{ev("under_option", "2026-12-01"), ev("active", "2026-12-02"),
		ev("removed", "2026-12-04"), ev("active", "2026-12-05")}
	rep, err := Compute(rows, Filter{By: "month", From: date("2026-12-01"), StatusSince: date("2026-12-03")})
	if err != nil {
		t.Fatal(err)
	}
	p := rep.Periods[0]
	if p.Taken != 0 || p.MonthsOfSupply != 0 {
		t.Errorf("supply without taken: taken %d months %.1f", p.Taken, p.MonthsOfSupply)
	}
	if p.Reopened != 0 || p.Relisted != 1 {
		t.Errorf("reopened %d (12-02 predates the history), relisted %d", p.Reopened, p.Relisted)
	}
}
