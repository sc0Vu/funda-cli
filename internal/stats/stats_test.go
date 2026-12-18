package stats

import (
	"fmt"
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
