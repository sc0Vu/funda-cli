package app

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"

	"github.com/sc0vu/funda-cli/internal/stats"
	"github.com/sc0vu/funda-cli/internal/store"
)

func runStats(ctx context.Context, s *store.Store, args []string) error {
	if len(args) > 0 && args[0] == "build" {
		return runStatsBuild(ctx, s, args[1:])
	}
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	category := fs.String("category", "all", "rent, buy, newbuild or all")
	city := fs.String("city", "", "cities, comma separated, e.g. utrecht,amstelveen (default: all)")
	postcode := fs.String("postcode", "", "postcode areas, e.g. 35,1181-1189 (only listings with fetched details)")
	by := fs.String("by", "day", "day, month or year")
	from := fs.String("from", "", "first period: 2026, 2026-11 or 2026-11-01 (default: 30 days, 12 months or all years back)")
	to := fs.String("to", "", "last period (default: the latest sync)")
	segment := fs.String("segment", "", "also split the range by price, area, bedrooms, energy or postcode")
	jsonOut := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: funda stats [--source NAME] [--category rent|buy|newbuild|all] [--city A,B] [--postcode AREAS] [--by day|month|year] [--from DATE] [--to DATE] [--segment price|area|bedrooms|energy|postcode] [--json]")
	}
	f, err := stats.ParseFilter(*source, *category, *city, *postcode, *by, *from, *to)
	if err != nil {
		return err
	}
	if f.Segment, err = stats.ParseSegment(*segment, f.Category); err != nil {
		return err
	}
	rep, err := stats.Load(ctx, s, f)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(rep)
	}
	printStats(rep)
	return nil
}

func printStats(rep stats.Report) {
	where := "all cities"
	if len(rep.Cities) > 0 {
		where = strings.Join(rep.Cities, ", ")
	}
	if len(rep.Postcodes) > 0 {
		where += ", postcodes " + strings.Join(rep.Postcodes, ", ")
	}
	fmt.Printf("%s %s listings in %s, by %s\n", rep.Source, rep.Category, where, rep.By)
	if len(rep.Periods) == 0 {
		fmt.Println("No data. Run funda sync first; statistics grow with every sync.")
		return
	}
	fmt.Printf("Data from %s to %s (sync history)\n\n", rep.DataFrom, rep.DataTo)
	prices := rep.Category != "all"
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	header := "Period\tOn market\tNew\tLeft\tSyncs\t"
	if prices {
		header += "Median price (new)\tMedian €/m²\t"
	}
	fmt.Fprintln(tw, header)
	for _, p := range rep.Periods {
		line := fmt.Sprintf("%s\t%d\t%d\t%d\t%d\t", p.Period, p.OnMarket, p.New, p.Left, p.SyncDays)
		if prices {
			line += fmt.Sprintf("%s\t%s\t", euroOrDash(p.MedianPrice), euroOrDash(p.MedianPricePerM2))
		}
		fmt.Fprintln(tw, line)
	}
	tw.Flush()
	fmt.Println("\nOn market: listed at any time in the period. New: first seen by sync then")
	fmt.Println("(not counting a source's first full sync). Left: last seen then, gone since.")
	fmt.Println("Syncs: days with a sync; after a gap, new and left pile up on the next sync.")
	if prices {
		fmt.Println("Prices: new listings with fetched details only.")
	}
	if len(rep.Postcodes) > 0 {
		fmt.Println("Postcode filter: only listings with fetched details have a postcode.")
	}
	printStatusStats(rep)
	printMarketStats(rep, prices)
	if rep.Category == "rent" {
		printRentStats(rep)
	}
	printSegments(rep, prices)
}

// printMarketStats prints price cuts, listed prices, how listings left and
// listings back on the market.
func printMarketStats(rep stats.Report, prices bool) {
	fmt.Println("\nMarket:")
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	header := "Period\tPrice cuts (median)\tDays to first cut\t"
	if prices {
		header += "Median price (listed)\t"
	}
	fmt.Fprintln(tw, header+"Left: taken / available / unchecked\tReopened\tRelisted\t")
	for _, p := range rep.Periods {
		cuts := fmt.Sprint(p.PriceCuts)
		if p.PriceCuts > 0 {
			cuts = fmt.Sprintf("%d (%.1f%%)", p.PriceCuts, p.MedianPriceCutPct)
		}
		days := "-"
		if p.CutTimed > 0 {
			days = fmt.Sprintf("%.0f (%d)", p.MedianDaysToCut, p.CutTimed)
		}
		line := fmt.Sprintf("%s\t%s\t%s\t", p.Period, cuts, days)
		if prices {
			line += euroOrDash(p.MedianPriceListed) + "\t"
		}
		back := func(n int) string {
			if !p.StatusTracked {
				return "-"
			}
			return fmt.Sprint(n)
		}
		fmt.Fprintf(tw, "%s%d / %d / %d\t%s\t%s\t\n", line, p.LeftTaken, p.LeftAvailable, p.LeftUnchecked, back(p.Reopened), back(p.Relisted))
	}
	tw.Flush()
	fmt.Println("\nPrice cuts: drops the monitor recorded in the period, median size in brackets;")
	fmt.Println("only listings the monitor refreshes have them. Days to first cut: first seen to")
	fmt.Println("first drop, for listings new since the first full sync (count in brackets).")
	if prices {
		fmt.Println("Median price (listed): listings on the market on the period's last day, at")
		fmt.Println("their latest known price.")
	}
	fmt.Println("Left: by last known status before leaving: under option, rented or sold (taken);")
	fmt.Println("available (let or sold between two checks, or withdrawn); never checked.")
	fmt.Println("Reopened: available again after under option, rented or sold. Relisted: available")
	fmt.Println("again after it was confirmed removed.")
}

// printRentStats prints the median rental costs of new listings.
func printRentStats(rep stats.Report) {
	fmt.Println("\nRental costs (new listings with fetched details):")
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "Period\tService costs\tDeposit\tRequired income\t")
	for _, p := range rep.Periods {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t\n", p.Period, euroOrDash(p.MedianServiceCost), euroOrDash(p.MedianDeposit), euroOrDash(p.MedianRequiredIncome))
	}
	tw.Flush()
	fmt.Println("\nMedians. Required income is per year.")
}

// printSegments prints the report range split by --segment.
func printSegments(rep stats.Report, prices bool) {
	if rep.SegmentBy == "" {
		return
	}
	fmt.Printf("\nBy %s, %s to %s:\n", rep.SegmentBy, rep.From, rep.To)
	if len(rep.Segments) == 0 {
		fmt.Println("No listings.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	header := "Segment\tListings\t"
	if prices {
		header += "Median price\t"
	}
	fmt.Fprintln(tw, header+"Taken\tDays to taken (median / avg)\tPrice cut (median)\t")
	for _, s := range rep.Segments {
		line := fmt.Sprintf("%s\t%d\t", s.Segment, s.Listings)
		if prices {
			line += euroOrDash(s.MedianPrice) + "\t"
		}
		days := "-"
		if s.TakenTimed > 0 {
			days = fmt.Sprintf("%.0f / %.1f (%d)", s.MedianDaysToTaken, s.AvgDaysToTaken, s.TakenTimed)
		}
		cut := fmt.Sprint(s.PriceCut)
		if s.PriceCut > 0 {
			cut = fmt.Sprintf("%d (%.1f%%)", s.PriceCut, s.MedianPriceCutPct)
		}
		fmt.Fprintf(tw, "%s%d\t%s\t%s\t\n", line, s.Taken, days, cut)
	}
	tw.Flush()
	fmt.Println("\nListings: on the market at any time in the range. Taken and days to taken as in")
	fmt.Println("the status table. Price cut: listings with a recorded drop in the range.")
	if rep.SegmentBy == "energy" {
		fmt.Println("Energy: one group per letter; A holds A+ to A++++ and A1 to A4.")
	}
	if rep.SegmentBy == "bedrooms" {
		fmt.Println("Bedrooms 0: a studio, or a page that did not say.")
	}
}

// printStatusStats prints the status table: what the status history says
// about the listings on the market.
func printStatusStats(rep stats.Report) {
	since := ""
	if rep.StatusSince != "" {
		since = ", history since " + rep.StatusSince
	}
	fmt.Printf("\nStatus: %d of %d listings checked at least once%s.\n", rep.StatusKnown, rep.Listings, since)
	if rep.StatusKnown == 0 {
		fmt.Println("Run funda stats build --city CITY to check listing pages and record their status.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "Period\tAvailable\tUnder option\tRented/sold\tUnknown\tTaken (gone)\tDays to taken (median / avg)\tMonths of supply\t")
	for _, p := range rep.Periods {
		if !p.StatusTracked {
			fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t-\t-\t-\t\n", p.Period)
			continue
		}
		days := "-"
		if p.TakenTimed > 0 {
			days = fmt.Sprintf("%.0f / %.1f (%d)", p.MedianDaysToTaken, p.AvgDaysToTaken, p.TakenTimed)
		}
		supply := "-"
		if p.MonthsOfSupply > 0 {
			supply = fmt.Sprintf("%.1f", p.MonthsOfSupply)
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d (%d)\t%s\t%s\t\n", p.Period, p.Available, p.UnderOption, p.RentedOrSold, p.Unknown, p.Taken, p.TakenGone, days, supply)
	}
	tw.Flush()
	fmt.Println("\nAvailable / Under option / Rented/sold / Unknown: listings on the market on the")
	fmt.Println("period's last day, by last known status. Unknown: never checked or unreadable.")
	fmt.Println("Taken: seen available, then under option, rented or sold in the period, or gone")
	fmt.Println("from the listings after last seen available (gone; a withdrawn home looks the same).")
	fmt.Println("Days to taken: first seen to taken, for listings new since the first full sync")
	fmt.Println("(count in brackets); only as precise as how often statuses are checked.")
	fmt.Println("Months of supply: available at the period's end over taken per month; lower is a")
	fmt.Println("tighter market.")
	fmt.Println("- : before the status history started. More checks: funda stats build --city CITY.")
}

func euroOrDash(v float64) string {
	if v <= 0 {
		return "-"
	}
	s := fmt.Sprintf("%.0f", v)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return "€" + b.String()
}

// runStatsBuild checks listing pages to record their status (available,
// under option, rented or sold, removed) for the statistics, in any city.
// It is the monitor's refresh, run by hand: never-checked listings first,
// then the longest unchecked, one request per listing.
func runStatsBuild(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("stats build", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	city := fs.String("city", "", "cities, comma separated (default: all cities)")
	category := fs.String("category", "all", "rent, buy, newbuild or all")
	limit := fs.Int("limit", 200, "most listing pages to fetch in this run")
	olderThan := fs.Duration("older-than", 24*time.Hour, "skip listings checked more recently than this")
	delay := fs.Duration("delay", time.Second, "pause between requests")
	dryRun := fs.Bool("dry-run", false, "only count the listings that would be checked")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *limit <= 0 {
		return fmt.Errorf("usage: funda stats build [--city A,B] [--category rent|buy|newbuild|all] [--source NAME] [--limit 200] [--older-than 24h] [--delay 1s] [--dry-run]")
	}
	src := strings.ToLower(*source)
	if src != "all" {
		if _, err := sources.Get(src); err != nil {
			return err
		}
	}
	cat := model.NormalizeCategory(*category)
	cities := []string{""}
	if strings.TrimSpace(*city) != "" {
		cities = nil
		for _, c := range strings.Split(*city, ",") {
			if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
				cities = append(cities, c)
			}
		}
	}
	cutoff := time.Now().Add(-*olderThan)
	var refs []model.ListingRef
	for _, c := range cities {
		found, err := s.StatusCandidates(ctx, src, c, cat, cutoff, *limit-len(refs))
		if err != nil {
			return err
		}
		refs = append(refs, found...)
		if len(refs) >= *limit {
			break
		}
	}
	if *dryRun {
		fmt.Printf("%d listing(s) would be checked (limit %d)\n", len(refs), *limit)
		return nil
	}
	if len(refs) == 0 {
		fmt.Println("nothing to check: every listed home was checked recently (see --older-than)")
		return nil
	}
	// Next-check times as the monitor would set them with default settings.
	interval := monitor.DefaultStatusRefresh().Interval
	log := logging.For(ctx, logging.ComponentSync)
	counts := map[string]int{}
	failed := 0
	for i, r := range refs {
		if i > 0 && *delay > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(*delay):
			}
		}
		if err := ctx.Err(); err != nil {
			fmt.Printf("checked %d of %d before interrupt\n", i, len(refs))
			return err
		}
		_, _, code, _, fetchErr, err := refreshListing(ctx, s, r, interval)
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			return err
		}
		if fetchErr != nil {
			if ctx.Err() != nil {
				continue
			}
			failed++
			logFetchFailure(log, code)("listing fetch failed", "source", r.Source, "id", r.ID, "http_status", code, "err", fetchErr)
		}
		if lc, ok, err := s.Lifecycle(ctx, r.Source, r.ID); err == nil && ok {
			counts[lc.Status]++
		}
		if (i+1)%25 == 0 {
			fmt.Printf("checked %d of %d\n", i+1, len(refs))
		}
	}
	var parts []string
	for _, st := range []string{"active", "under_option", "unavailable", "suspected_removed", "removed", "unknown"} {
		if counts[st] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", st, counts[st]))
		}
	}
	fmt.Printf("checked %d listing(s), %d failed: %s\n", len(refs), failed, strings.Join(parts, ", "))
	return nil
}
