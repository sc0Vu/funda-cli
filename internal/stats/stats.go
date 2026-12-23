// Package stats computes housing market statistics from the listings the
// database has seen: per day, month or year, how many listings were on the
// market, how many were new, how many left, and the median asking price of
// the new ones. It needs no extra requests: it reads when each listing was
// first and last seen by sync. See STATS.md.
package stats

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// Filter selects listings. Cities match the city on the listing (lower
// case); Postcodes are areas as model.ParsePostcodes returns them and only
// match listings with fetched details.
type Filter struct {
	Source    string
	Category  string
	Cities    []string
	Postcodes []string
	// By is "day", "month" or "year".
	By string
	// From and To bound the periods (inclusive, UTC days); zero means a
	// default range ending at the newest data.
	From time.Time
	To   time.Time
	// StatusSince is the first day of the status history (set by Load);
	// periods ending before it get no status counts. Zero: no limit.
	StatusSince time.Time
	// Segment splits the whole report range by a listing property:
	// "price", "area", "bedrooms", "energy" or "postcode"; "" for none.
	// See ParseSegment.
	Segment string
}

// Period is one row of a report.
type Period struct {
	// Period is "2026-12-18", "2026-12" or "2026".
	Period string `json:"period"`
	// OnMarket counts listings on the market at any time in the period.
	OnMarket int `json:"on_market"`
	// New counts listings first seen in the period, except those found by
	// the first sync of their source, category and city (already listed).
	New int `json:"new"`
	// Left counts listings whose last day on the market is in the period:
	// gone from the source's listings, or confirmed removed by the monitor.
	Left int `json:"left"`
	// SyncDays counts days in the period on which a sync found at least
	// one new listing: a sign of how complete the period's data is. New
	// listings pile up on the first sync after a gap.
	SyncDays int `json:"sync_days"`
	// Priced counts new listings with a known price; the medians use them.
	Priced           int     `json:"priced"`
	MedianPrice      float64 `json:"median_price,omitempty"`
	MedianPricePerM2 float64 `json:"median_price_per_m2,omitempty"`

	// StatusTracked is false for periods that ended before the status
	// history started; their status columns are zero, not measured.
	StatusTracked bool `json:"status_tracked"`
	// Status columns, from the status history (monitor refreshes and
	// "funda stats build"): listings still on the market at the end of
	// the period (the last day, or the report's end; a listing that left
	// that day is gone), by their last known status then.
	Available   int `json:"available"`
	UnderOption int `json:"under_option"`
	// RentedOrSold: still listed, but marked rented or sold.
	RentedOrSold int `json:"rented_or_sold"`
	// Unknown: on the market with no readable status yet (never checked,
	// or only failed checks or an unrecognised status).
	Unknown int `json:"unknown"`
	// Taken counts listings seen available and then, in the period, seen
	// under option, rented or sold, or gone from the source's listings
	// (TakenGone of them; a withdrawn home looks the same).
	Taken     int `json:"taken"`
	TakenGone int `json:"taken_gone"`
	// DaysToTaken: from first seen to taken, over the period's taken
	// listings that were new after their source's first full sync.
	TakenTimed        int     `json:"taken_timed"`
	MedianDaysToTaken float64 `json:"median_days_to_taken,omitempty"`
	AvgDaysToTaken    float64 `json:"avg_days_to_taken,omitempty"`
	// MonthsOfSupply: how many months the available listings at the
	// period's end would last at the period's rate of taken listings.
	// Zero when nothing was taken or statuses are not tracked.
	MonthsOfSupply float64 `json:"months_of_supply,omitempty"`

	// Left split by the listing's last known status before it left:
	// under option, rented or sold (LeftTaken), available (LeftAvailable:
	// let or sold between two checks, or withdrawn) or never checked.
	LeftTaken     int `json:"left_taken"`
	LeftAvailable int `json:"left_available"`
	LeftUnchecked int `json:"left_unchecked"`

	// Reopened: listings available again after under option, rented or
	// sold (a deal fell through). Relisted: available again after the
	// monitor confirmed them removed.
	Reopened int `json:"reopened"`
	Relisted int `json:"relisted"`

	// PriceCuts counts recorded price drops in the period (the monitor
	// records them for the listings it refreshes); MedianPriceCutPct is
	// their median size in percent of the old price.
	PriceCuts         int     `json:"price_cuts"`
	MedianPriceCutPct float64 `json:"median_price_cut_pct,omitempty"`
	// DaysToCut: from first seen to the listing's first price drop, for
	// first drops in the period of listings new since the first full sync.
	CutTimed        int     `json:"cut_timed"`
	MedianDaysToCut float64 `json:"median_days_to_cut,omitempty"`

	// MedianPriceListed: median asking price of the listings on the market
	// at the period's end, at their latest known price.
	MedianPriceListed float64 `json:"median_price_listed,omitempty"`

	// Rental costs of the period's new listings with fetched rental
	// details; zero when none is known.
	MedianServiceCost    float64 `json:"median_service_cost,omitempty"`
	MedianDeposit        float64 `json:"median_deposit,omitempty"`
	MedianRequiredIncome float64 `json:"median_required_income,omitempty"`
}

// Segment is one group of a segmented report, over the whole report range.
type Segment struct {
	// Segment is the group's label, e.g. "€1,000–1,500", "60–80 m²", "2",
	// "A", "3511" or "unknown".
	Segment string `json:"segment"`
	// Listings on the market at any time in the range.
	Listings int `json:"listings"`
	// MedianPrice of those listings with a known price.
	MedianPrice float64 `json:"median_price,omitempty"`
	// Taken, TakenTimed, MedianDaysToTaken and AvgDaysToTaken as in
	// Period, over the range.
	Taken             int     `json:"taken"`
	TakenTimed        int     `json:"taken_timed"`
	MedianDaysToTaken float64 `json:"median_days_to_taken,omitempty"`
	AvgDaysToTaken    float64 `json:"avg_days_to_taken,omitempty"`
	// PriceCut counts listings with a recorded price drop in the range;
	// MedianPriceCutPct is the median size of those drops.
	PriceCut          int     `json:"price_cut"`
	MedianPriceCutPct float64 `json:"median_price_cut_pct,omitempty"`
}

// Report is the result of Compute.
type Report struct {
	Source    string   `json:"source"`
	Category  string   `json:"category"`
	Cities    []string `json:"cities"`
	Postcodes []string `json:"postcodes"`
	By        string   `json:"by"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	// DataFrom and DataTo are the first and last sync days in the data.
	DataFrom string `json:"data_from,omitempty"`
	DataTo   string `json:"data_to,omitempty"`
	Listings int    `json:"listings"`
	// StatusKnown counts the listings with at least one recorded status.
	StatusKnown int `json:"status_known"`
	// StatusSince is the day the status history started.
	StatusSince string   `json:"status_since,omitempty"`
	Periods     []Period `json:"periods"`
	// SegmentBy and Segments: the report range split by Filter.Segment;
	// empty without one.
	SegmentBy string    `json:"segment_by,omitempty"`
	Segments  []Segment `json:"segments,omitempty"`
}

// Segments are the properties a report can be split by.
var Segments = []string{"price", "area", "bedrooms", "energy", "postcode"}

// ParseSegment validates a segment name for a category ("" for none).
// Price bands differ for renting and buying, so "price" needs one category.
func ParseSegment(v, category string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || v == "none" {
		return "", nil
	}
	for _, s := range Segments {
		if v == s {
			if v == "price" && (category == "" || category == "all") {
				return "", fmt.Errorf("segment price needs a category: rent, buy or newbuild")
			}
			return v, nil
		}
	}
	return "", fmt.Errorf("unknown segment %q (use %s)", v, strings.Join(Segments, ", "))
}

// ParseBy normalizes a granularity name.
func ParseBy(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "day", "daily", "d":
		return "day", nil
	case "month", "monthly", "m":
		return "month", nil
	case "year", "yearly", "y":
		return "year", nil
	}
	return "", fmt.Errorf("unknown period %q (use day, month or year)", v)
}

// ParseDate reads 2026, 2026-12 or 2026-12-18. end picks the last day of
// a year or month instead of the first.
func ParseDate(v string, end bool) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	for _, f := range []struct {
		layout string
		next   func(time.Time) time.Time
	}{
		{"2006-01-02", func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }},
		{"2006-01", func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }},
		{"2006", func(t time.Time) time.Time { return t.AddDate(1, 0, 0) }},
	} {
		if t, err := time.Parse(f.layout, v); err == nil {
			if end {
				t = f.next(t).AddDate(0, 0, -1)
			}
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date %q (use 2026, 2026-12 or 2026-12-18)", v)
}

// ParseFilter validates the options shared by "funda stats" and
// GET /api/v1/stats. city is comma separated; postcode uses the search
// syntax (prefixes and LO-HI ranges); dates are 2026, 2026-12 or
// 2026-12-18.
func ParseFilter(source, category, city, postcode, by, from, to string) (Filter, error) {
	f := Filter{Source: strings.ToLower(strings.TrimSpace(source)), Category: model.NormalizeCategory(category)}
	if f.Source == "" {
		f.Source = "all"
	}
	if f.Source != "all" {
		if _, err := sources.Get(f.Source); err != nil {
			return f, err
		}
	}
	switch f.Category {
	case "":
		f.Category = "all"
	case "all", "rent", "buy", "newbuild":
	default:
		return f, fmt.Errorf("unknown category %q (use rent, buy, newbuild or all)", category)
	}
	for _, c := range strings.Split(city, ",") {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			f.Cities = append(f.Cities, c)
		}
	}
	codes, err := model.ParsePostcodes(postcode)
	if err != nil {
		return f, err
	}
	f.Postcodes = codes
	if f.By, err = ParseBy(by); err != nil {
		return f, err
	}
	if f.From, err = ParseDate(from, false); err != nil {
		return f, err
	}
	if f.To, err = ParseDate(to, true); err != nil {
		return f, err
	}
	if !f.From.IsZero() && !f.To.IsZero() && f.To.Before(f.From) {
		return f, fmt.Errorf("--to is before --from")
	}
	return f, nil
}

// Load reads the listings for f from the store and computes the report.
func Load(ctx context.Context, s *store.Store, f Filter) (Report, error) {
	rows, err := s.StatRows(ctx, f.Source, f.Category, f.Cities)
	if err != nil {
		return Report{}, err
	}
	since, err := s.StatusHistorySince(ctx)
	if err != nil {
		return Report{}, err
	}
	if since != "" {
		if f.StatusSince, err = day(since); err != nil {
			return Report{}, err
		}
	}
	return Compute(rows, f)
}

// baselineShare is the share of a group's listings its first full sync
// must find. Days before it saw only strays (a single fetched listing, a
// partial run), not the market.
const baselineShare = 0.10

// Compute builds the report from rows. Sync history is judged per group:
// a city for sources that sync per city, the whole source and category
// otherwise. A group's baseline is its first full sync: the first day
// that found at least baselineShare of the group's listings. Listings
// seen on or before it were already on the market (not new), and the
// group's data starts there. A listing missing from its group's latest
// sync has left the market.
func Compute(rows []store.StatRow, f Filter) (Report, error) {
	by, err := ParseBy(f.By)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Source: orAll(f.Source), Category: orAll(f.Category), Cities: f.Cities, Postcodes: f.Postcodes, By: by, Periods: []Period{}}
	if rep.Cities == nil {
		rep.Cities = []string{}
	}
	if rep.Postcodes == nil {
		rep.Postcodes = []string{}
	}
	type item struct {
		group                    string
		first, last, removed     time.Time
		price, area              float64
		parsed                   bool
		matches                  bool
		events                   []event
		drops                    []drop
		category, postcode       string
		energy                   string
		bedrooms                 int
		service, deposit, income float64
	}
	items := make([]item, 0, len(rows))
	perDay := map[string]map[time.Time]int{}
	total := map[string]int{}
	lastSync := map[string]time.Time{}
	var dataTo time.Time
	for _, r := range rows {
		first, err1 := day(r.FirstSeen)
		last, err2 := day(r.LastSeen)
		if err1 != nil || err2 != nil {
			continue
		}
		it := item{group: groupKey(r), first: first, last: last, price: r.Price, area: r.LivingArea, parsed: r.Parsed,
			category: r.Category, postcode: r.PostalCode, energy: r.EnergyLabel, bedrooms: r.Bedrooms,
			service: r.ServiceCost, deposit: r.Deposit, income: r.RequiredIncome}
		if r.RemovedAt != "" {
			it.removed, _ = day(r.RemovedAt)
		}
		it.matches = len(f.Postcodes) == 0 || (r.PostalCode != "" && model.MatchPostcode(r.PostalCode, f.Postcodes))
		for _, e := range r.Events {
			if d, err := day(e.ObservedAt); err == nil {
				it.events = append(it.events, event{d, e.Status})
			}
		}
		// Drops on a page that was not the listing (an MVGM redirect to the
		// overview read as "€500") and cuts of half the price or more are
		// parse errors, not price cuts.
		for _, d := range r.Drops {
			t, err := day(d.RecordedAt)
			if err != nil || !r.Parsed || d.From <= 0 || d.To <= 0 || d.To >= d.From {
				continue
			}
			if pct := (d.From - d.To) / d.From * 100; pct < maxCutPct {
				it.drops = append(it.drops, drop{t, pct})
			}
		}
		if perDay[it.group] == nil {
			perDay[it.group] = map[time.Time]int{}
		}
		perDay[it.group][first]++
		total[it.group]++
		if t, ok := lastSync[it.group]; !ok || last.After(t) {
			lastSync[it.group] = last
		}
		if last.After(dataTo) {
			dataTo = last
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return rep, nil
	}
	baseline := map[string]time.Time{}
	var dataFrom time.Time
	for g, days := range perDay {
		keys := make([]time.Time, 0, len(days))
		for d := range days {
			keys = append(keys, d)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i].Before(keys[j]) })
		b := keys[len(keys)-1]
		for _, d := range keys {
			if float64(days[d]) >= baselineShare*float64(total[g]) {
				b = d
				break
			}
		}
		baseline[g] = b
		if dataFrom.IsZero() || b.Before(dataFrom) {
			dataFrom = b
		}
	}
	rep.DataFrom, rep.DataTo = dataFrom.Format("2006-01-02"), dataTo.Format("2006-01-02")

	to := f.To
	if to.IsZero() || to.After(dataTo) {
		to = dataTo
	}
	from := f.From
	if from.IsZero() {
		switch by {
		case "day":
			from = to.AddDate(0, 0, -29)
		case "month":
			from = time.Date(to.Year(), to.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -11, 0)
		default:
			from = dataFrom
		}
	}
	if from.Before(dataFrom) {
		from = dataFrom
	}
	from = bucketStart(from, by)
	if to.Before(from) {
		return rep, nil
	}
	rep.From, rep.To = from.Format("2006-01-02"), to.Format("2006-01-02")

	var starts []time.Time
	for t := from; !t.After(to); t = next(t, by) {
		starts = append(starts, t)
		rep.Periods = append(rep.Periods, Period{Period: label(t, by)})
	}
	index := func(t time.Time) int {
		return sort.Search(len(starts), func(i int) bool { return starts[i].After(t) }) - 1
	}
	diff := make([]int, len(starts)+1)
	ends := make([]time.Time, len(starts))
	for i, t := range starts {
		ends[i] = minTime(next(t, by).AddDate(0, 0, -1), to)
	}
	takenDays := make([][]float64, len(starts))
	syncDays := map[time.Time]bool{}
	prices := make([][]float64, len(starts))
	perM2 := make([][]float64, len(starts))
	listed := make([][]float64, len(starts))
	cutPcts := make([][]float64, len(starts))
	cutDays := make([][]float64, len(starts))
	service := make([][]float64, len(starts))
	deposit := make([][]float64, len(starts))
	income := make([][]float64, len(starts))
	type segAcc struct {
		Segment
		order                 int
		prices, days, cutPcts []float64
	}
	segs := map[string]*segAcc{}
	for _, it := range items {
		if !it.matches {
			continue
		}
		rep.Listings++
		start := maxTime(it.first, baseline[it.group])
		end := it.last
		left := it.last.Before(lastSync[it.group])
		if !it.removed.IsZero() {
			left = true
			if it.removed.Before(end) {
				end = it.removed
			}
		}
		if !left {
			end = to // still on the market
		}
		if end.Before(start) {
			continue // a stray that left before its group's first full sync
		}
		var seg *segAcc
		if s, e := maxTime(start, from), minTime(end, to); !s.After(e) {
			diff[index(s)]++
			diff[index(e)+1]--
			if f.Segment != "" {
				label, order := segmentOf(f.Segment, it.category, it.price, it.area, it.parsed, it.bedrooms, it.energy, it.postcode)
				if seg = segs[label]; seg == nil {
					seg = &segAcc{Segment: Segment{Segment: label}, order: order}
					segs[label] = seg
				}
				seg.Listings++
				if it.price > 0 && it.parsed {
					seg.prices = append(seg.prices, it.price)
				}
			}
		}
		if it.first.After(baseline[it.group]) && inRange(it.first, from, to) {
			i := index(it.first)
			rep.Periods[i].New++
			if it.price > 0 && it.parsed {
				rep.Periods[i].Priced++
				prices[i] = append(prices[i], it.price)
				if it.area > 0 {
					perM2[i] = append(perM2[i], it.price/it.area)
				}
			}
			if it.service > 0 {
				service[i] = append(service[i], it.service)
			}
			if it.deposit > 0 {
				deposit[i] = append(deposit[i], it.deposit)
			}
			if it.income > 0 {
				income[i] = append(income[i], it.income)
			}
		}
		evs := states(it.events)
		if left && inRange(end, from, to) {
			p := &rep.Periods[index(end)]
			p.Left++
			last := ""
			for _, e := range evs {
				if e.day.After(end) {
					break
				}
				last = e.status
			}
			switch last {
			case "":
				p.LeftUnchecked++
			case "active":
				p.LeftAvailable++
			default:
				p.LeftTaken++
			}
		}
		// Asking price of the listings on the market at each period's end.
		if it.price > 0 && it.parsed {
			for i, pt := range ends {
				if !pt.Before(start) && !pt.After(end) && !(left && !pt.Before(end)) {
					listed[i] = append(listed[i], it.price)
				}
			}
		}
		// Price drops; the first one also times how long the asking price held.
		cut := false
		for k, d := range it.drops {
			if !inRange(d.day, from, to) {
				continue
			}
			i := index(d.day)
			rep.Periods[i].PriceCuts++
			cutPcts[i] = append(cutPcts[i], d.pct)
			if k == 0 && it.first.After(baseline[it.group]) && !d.day.Before(it.first) {
				rep.Periods[i].CutTimed++
				cutDays[i] = append(cutDays[i], d.day.Sub(it.first).Hours()/24)
			}
			if seg != nil {
				seg.cutPcts = append(seg.cutPcts, d.pct)
				cut = true
			}
		}
		if cut {
			seg.PriceCut++
		}
		// Back on the market: available again after a deal (reopened) or
		// after confirmed removal (relisted).
		prev := ""
		for _, e := range it.events {
			switch e.status {
			case "active", "under_option", "unavailable", "removed":
			default:
				continue
			}
			if e.status == "active" && prev != "" && prev != "active" && inRange(e.day, from, to) && !e.day.Before(f.StatusSince) {
				if prev == "removed" {
					rep.Periods[index(e.day)].Relisted++
				} else {
					rep.Periods[index(e.day)].Reopened++
				}
			}
			prev = e.status
		}
		if len(evs) > 0 {
			rep.StatusKnown++
		}
		// Status at each period's end. Before its first check a listing's
		// status is unknown, except that one first checked available is
		// taken to have been available since it appeared.
		for i, pt := range ends {
			// On the market at the end of pt: a listing that left that day
			// (last seen, or removed) is gone by then.
			if pt.Before(start) || pt.After(end) || (left && !pt.Before(end)) || pt.Before(f.StatusSince) {
				continue
			}
			st := "unknown"
			if len(evs) > 0 && evs[0].status == "active" {
				st = "active"
			}
			for _, e := range evs {
				if e.day.After(pt) {
					break
				}
				st = e.status
			}
			p := &rep.Periods[i]
			switch st {
			case "active":
				p.Available++
			case "under_option":
				p.UnderOption++
			case "unavailable":
				p.RentedOrSold++
			default:
				p.Unknown++
			}
		}
		taken := func(d time.Time, gone bool) {
			if !inRange(d, from, to) || d.Before(f.StatusSince) {
				return
			}
			i := index(d)
			rep.Periods[i].Taken++
			if gone {
				rep.Periods[i].TakenGone++
			}
			if seg != nil {
				seg.Taken++
			}
			if it.first.After(baseline[it.group]) && !d.Before(it.first) {
				rep.Periods[i].TakenTimed++
				takenDays[i] = append(takenDays[i], d.Sub(it.first).Hours()/24)
				if seg != nil {
					seg.TakenTimed++
					seg.days = append(seg.days, d.Sub(it.first).Hours()/24)
				}
			}
		}
		for k, e := range evs {
			if k > 0 && evs[k-1].status == "active" && (e.status == "under_option" || e.status == "unavailable") {
				taken(e.day, false)
			}
		}
		// Last seen available, then gone: most often let or sold between two
		// checks. Counted on the day it was last seen.
		if n := len(evs); left && n > 0 && evs[n-1].status == "active" && !evs[n-1].day.After(end) {
			taken(end, true)
		}
	}
	for _, days := range perDay {
		for d := range days {
			if inRange(d, from, to) {
				syncDays[d] = true
			}
		}
	}
	for d := range syncDays {
		rep.Periods[index(d)].SyncDays++
	}
	if !f.StatusSince.IsZero() {
		rep.StatusSince = f.StatusSince.Format("2006-01-02")
	}
	running := 0
	for i := range rep.Periods {
		running += diff[i]
		rep.Periods[i].OnMarket = running
		rep.Periods[i].StatusTracked = !ends[i].Before(f.StatusSince)
		rep.Periods[i].MedianDaysToTaken = median(takenDays[i])
		rep.Periods[i].AvgDaysToTaken = mean(takenDays[i])
		rep.Periods[i].MedianPrice = median(prices[i])
		rep.Periods[i].MedianPricePerM2 = median(perM2[i])
		p := &rep.Periods[i]
		p.MedianPriceListed = median(listed[i])
		p.MedianPriceCutPct = median1(cutPcts[i])
		p.MedianDaysToCut = median(cutDays[i])
		p.MedianServiceCost = median(service[i])
		p.MedianDeposit = median(deposit[i])
		p.MedianRequiredIncome = median(income[i])
		if p.StatusTracked && p.Taken > 0 {
			days := ends[i].Sub(starts[i]).Hours()/24 + 1
			p.MonthsOfSupply = round1(float64(p.Available) / (float64(p.Taken) / days * daysPerMonth))
		}
	}
	if f.Segment != "" {
		rep.SegmentBy = f.Segment
		rep.Segments = []Segment{}
		list := make([]*segAcc, 0, len(segs))
		for _, s := range segs {
			s.MedianPrice = median(s.prices)
			s.MedianDaysToTaken = median(s.days)
			s.AvgDaysToTaken = mean(s.days)
			s.MedianPriceCutPct = median1(s.cutPcts)
			list = append(list, s)
		}
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i], list[j]
			if a.order != b.order {
				return a.order < b.order
			}
			if a.Listings != b.Listings {
				return a.Listings > b.Listings
			}
			return a.Segment.Segment < b.Segment.Segment
		})
		for _, s := range list {
			rep.Segments = append(rep.Segments, s.Segment)
		}
	}
	return rep, nil
}

// maxCutPct: a recorded drop this large (in percent) is a parse error.
const maxCutPct = 50

// daysPerMonth turns a daily rate into a monthly one.
const daysPerMonth = 30.44

// unknownOrder sorts the "unknown" segment last.
const unknownOrder = 1000

type band struct {
	below float64 // upper bound, exclusive; 0 for the last band
	label string
}

var (
	rentBands = []band{{1000, "< €1,000"}, {1500, "€1,000–1,500"}, {2000, "€1,500–2,000"}, {2500, "€2,000–2,500"}, {0, "≥ €2,500"}}
	buyBands  = []band{{300000, "< €300k"}, {400000, "€300–400k"}, {500000, "€400–500k"}, {750000, "€500–750k"}, {1000000, "€750k–1M"}, {0, "≥ €1M"}}
	areaBands = []band{{40, "< 40 m²"}, {60, "40–60 m²"}, {80, "60–80 m²"}, {100, "80–100 m²"}, {150, "100–150 m²"}, {0, "≥ 150 m²"}}
)

func inBand(v float64, bands []band) (string, int) {
	for i, b := range bands {
		if b.below == 0 || v < b.below {
			return b.label, i
		}
	}
	return "unknown", unknownOrder
}

// segmentOf is the segment label of a listing and its sort order; equal
// orders sort by listings, most first (postcode areas).
func segmentOf(by, category string, price, area float64, parsed bool, bedrooms int, energy, postcode string) (string, int) {
	switch by {
	case "price":
		if price <= 0 || !parsed {
			break
		}
		if category == "rent" {
			return inBand(price, rentBands)
		}
		return inBand(price, buyBands)
	case "area":
		if area > 0 {
			return inBand(area, areaBands)
		}
	case "bedrooms":
		// 0 is a studio, or a page that did not say.
		if !parsed {
			break
		}
		if bedrooms >= 5 {
			return "5+", 5
		}
		return fmt.Sprint(bedrooms), bedrooms
	case "energy":
		// One group per letter: A holds A+ to A++++ and A1 to A4.
		if e := strings.ToUpper(strings.TrimSpace(energy)); e != "" && e[0] >= 'A' && e[0] <= 'G' {
			return e[:1], int(e[0] - 'A')
		}
	case "postcode":
		if len(postcode) >= 4 {
			return postcode[:4], 0
		}
	}
	return "unknown", unknownOrder
}

// groupKey is the sync group of a row: city-scoped sources sync each city
// on its own, so a city's own sync history decides what is new or gone.
func groupKey(r store.StatRow) string {
	key := r.Source + "|" + r.Category
	if src, err := sources.Get(r.Source); err != nil || src.CityScoped() {
		key += "|" + r.City
	}
	return key
}

func day(s string) (time.Time, error) {
	if len(s) < 10 {
		return time.Time{}, fmt.Errorf("bad time %q", s)
	}
	return time.Parse("2006-01-02", s[:10])
}

func bucketStart(t time.Time, by string) time.Time {
	switch by {
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	case "year":
		return time.Date(t.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return t
}

func next(t time.Time, by string) time.Time {
	switch by {
	case "month":
		return t.AddDate(0, 1, 0)
	case "year":
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 0, 1)
}

func label(t time.Time, by string) string {
	switch by {
	case "month":
		return t.Format("2006-01")
	case "year":
		return t.Format("2006")
	}
	return t.Format("2006-01-02")
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	m := v[len(v)/2]
	if len(v)%2 == 0 {
		m = (v[len(v)/2-1] + m) / 2
	}
	return float64(int64(m + 0.5))
}

// median1 is the median rounded to one decimal.
func median1(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	m := v[len(v)/2]
	if len(v)%2 == 0 {
		m = (v[len(v)/2-1] + m) / 2
	}
	return round1(m)
}

func round1(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }

func inRange(t, from, to time.Time) bool { return !t.Before(from) && !t.After(to) }
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func orAll(v string) string {
	if v == "" {
		return "all"
	}
	return v
}

// drop is one dated price drop, in percent of the old price.
type drop struct {
	day time.Time
	pct float64
}

// event is one dated status observation.
type event struct {
	day    time.Time
	status string
}

// states keeps the observations that set a market state (available, under
// option, rented or sold), dropping repeats; removal ends the listing's
// time on the market elsewhere.
func states(in []event) []event {
	var out []event
	for _, e := range in {
		if e.status != "active" && e.status != "under_option" && e.status != "unavailable" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].status == e.status {
			continue
		}
		if n := len(out); n > 0 && out[n-1].day.Equal(e.day) {
			out[n-1] = e // two states on one day: the later one holds
			if n > 1 && out[n-2].status == e.status {
				out = out[:n-1]
			}
			continue
		}
		out = append(out, e)
	}
	return out
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return float64(int64(sum/float64(len(v))*10+0.5)) / 10
}
