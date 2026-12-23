package app

import (
	"context"
	"strings"
	"testing"

	"github.com/sc0vu/funda-cli/internal/stats"
)

func statsReport(category, segment string) stats.Report {
	return stats.Report{Source: "all", Category: category, By: "month", From: "2026-12-01", To: "2026-12-23",
		DataFrom: "2026-10-01", DataTo: "2026-12-23", Listings: 10, StatusKnown: 5, StatusSince: "2026-12-18",
		Periods: []stats.Period{
			{Period: "2026-11", OnMarket: 8, Left: 3, LeftUnchecked: 3},
			{Period: "2026-12", OnMarket: 10, StatusTracked: true, Available: 8, Taken: 2, MonthsOfSupply: 4.1,
				Left: 4, LeftTaken: 2, LeftAvailable: 1, LeftUnchecked: 1, Reopened: 3, Relisted: 1,
				PriceCuts: 2, MedianPriceCutPct: 5.5, CutTimed: 1, MedianDaysToCut: 12, MedianPriceListed: 1850,
				MedianServiceCost: 60, MedianDeposit: 3600, MedianRequiredIncome: 66000},
		},
		SegmentBy: segment,
		Segments: []stats.Segment{
			{Segment: "1", Listings: 4, MedianPrice: 1500, Taken: 2, TakenTimed: 2, MedianDaysToTaken: 5, AvgDaysToTaken: 6.5, PriceCut: 1, MedianPriceCutPct: 4.2},
			{Segment: "unknown", Listings: 6},
		}}
}

func TestPrintStatsMarketRentSegments(t *testing.T) {
	out := string(captureStdout(t, func() error { printStats(statsReport("rent", "bedrooms")); return nil }))
	for _, want := range []string{
		"Months of supply",
		"4.1",
		"Price cuts (median)",
		"2 (5.5%)",
		"12 (1)", // days to first cut
		"€1,850", // listed price
		"2 / 1 / 1",
		"Rental costs",
		"€3,600",
		"€66,000",
		"By bedrooms, 2026-12-01 to 2026-12-23:",
		"5 / 6.5 (2)",
		"1 (4.2%)",
		"Bedrooms 0: a studio",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// November predates the status history: no reopened or relisted counts.
	found := false
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "2026-11") || !strings.Contains(line, "0 / 0 / 3") {
			continue
		}
		found = true
		if f := strings.Fields(line); f[len(f)-2] != "-" || f[len(f)-1] != "-" {
			t.Errorf("november back-on-market not '-': %q", line)
		}
	}
	if !found {
		t.Errorf("no november market row:\n%s", out)
	}
}

func TestPrintStatsAllCategory(t *testing.T) {
	out := string(captureStdout(t, func() error { printStats(statsReport("all", "")); return nil }))
	for _, unwanted := range []string{"Median price (listed)", "Rental costs", "By bedrooms", "Median price (new)"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("category all prints %q:\n%s", unwanted, out)
		}
	}
	if !strings.Contains(out, "Market:") || !strings.Contains(out, "2 (5.5%)") {
		t.Errorf("market table missing:\n%s", out)
	}
}

func TestRunStatsBadSegment(t *testing.T) {
	ctx := context.Background()
	for _, args := range [][]string{{"--segment", "colour"}, {"--segment", "price"}} {
		if err := runStats(ctx, nil, args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
