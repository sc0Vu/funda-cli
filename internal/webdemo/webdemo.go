// Package webdemo is a pure-Go, offline command interpreter over a built-in
// sample dataset. It is used by the WebAssembly demo and never touches the
// network or the filesystem.
package webdemo

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/sc0vu/funda-cli/internal/alert"
	"github.com/sc0vu/funda-cli/internal/game"
	"github.com/sc0vu/funda-cli/internal/model"
)

const (
	searchUsage = "usage: search [--city NAME] [--category rent|buy] [--postcode AREAS]"
	showUsage   = "usage: show ID"
	guessUsage  = "usage: guess ID PRICE"
	notifyUsage = "usage: notify ID [new|reopened|price-drop]"
)

var properties, listings = loadProperties()

// details holds fictional rental conditions for listings whose landlord
// states an income requirement (3.5x the monthly rent).
var details = map[string]*model.RentalDetails{
	"1002": {Source: "demo", ListingID: "1002", IncomeMultiplier: 3.5, IncomeBasis: "monthly", RequiredIncome: 1650 * 3.5 * 12},
}

// postcodes maps listing ID to its normalized postcode.
var postcodes = func() map[string]string {
	m := map[string]string{}
	for id, l := range listings {
		m[id] = l.PostalCode
	}
	return m
}()

func loadProperties() ([]game.Property, map[string]model.Listing) {
	ls := []model.Listing{
		{ID: "1001", PostalCode: "3511AB", TransactionType: "sale", City: "Utrecht", Address: "Oudegracht 12", Price: 525000, LivingArea: 85, Rooms: 4, EnergyLabel: "B"},
		{ID: "1002", PostalCode: "3512PH", TransactionType: "rental", City: "Utrecht", Address: "Lange Nieuwstraat 5", Price: 1650, LivingArea: 62, Rooms: 3, EnergyLabel: "C"},
		{ID: "1003", PostalCode: "1016HM", TransactionType: "sale", City: "Amsterdam", Address: "Prinsengracht 220", Price: 875000, LivingArea: 110, Rooms: 5, EnergyLabel: "A"},
		{ID: "1004", PostalCode: "1015AB", TransactionType: "rental", City: "Amsterdam", Address: "Jordaanstraat 8", Price: 2400, LivingArea: 70, Rooms: 3, EnergyLabel: "B"},
		{ID: "1005", PostalCode: "3012BH", TransactionType: "sale", City: "Rotterdam", Address: "Witte de Withstraat 41", Price: 395000, LivingArea: 92, Rooms: 4, EnergyLabel: "C"},
		{ID: "1006", PostalCode: "3072AP", TransactionType: "rental", City: "Rotterdam", Address: "Kop van Zuid 3", Price: 1900, LivingArea: 78, Rooms: 3, EnergyLabel: "A"},
		{ID: "1007", PostalCode: "3581CN", TransactionType: "sale", City: "Utrecht", Address: "Maliebaan 77", Price: 640000, LivingArea: 135, Rooms: 6, EnergyLabel: "D"},
		{ID: "1008", PostalCode: "1053KN", TransactionType: "rental", City: "Amsterdam", Address: "Bilderdijkstraat 19", Price: 1250, LivingArea: 38, Rooms: 2, EnergyLabel: "E"},
	}
	byID := map[string]model.Listing{}
	for i := range ls {
		ls[i].HasDetails = true
		ls[i].Source = "demo"
		ls[i].Bedrooms = ls[i].Rooms - 1
		ls[i].URL = "https://example.com/listing/" + ls[i].ID
		byID[ls[i].ID] = ls[i]
	}
	return game.FromListings(ls, "all"), byID
}

func find(id string) (game.Property, bool) {
	for _, p := range properties {
		if p.ID == id {
			return p, true
		}
	}
	return game.Property{}, false
}

// Exec runs one command line and returns plain-text output.
func Exec(line string) string {
	f := strings.Fields(line)
	if len(f) == 0 {
		return ""
	}
	args := f[1:]
	switch strings.ToLower(f[0]) {
	case "help":
		return helpText
	case "about":
		return aboutText
	case "search":
		return search(args)
	case "show":
		return show(args)
	case "guess":
		return guess(args)
	case "notify":
		return notify(args)
	}
	return fmt.Sprintf("unknown command: %s. Type 'help' for available commands.", f[0])
}

const helpText = `Available commands:
  help                                      show this help
  about                                     about this demo
  search [--city NAME] [--category rent|buy] [--postcode AREAS]
                                            list sample listings; AREAS like
                                            3511, 3511AB or 1011-1019, comma-separated
  show ID                                   show listing details
  guess ID PRICE                            guess the price (euros) and get a score
  notify ID [new|reopened|price-drop]       preview the alert a watch would send
  clear                                     clear the screen`

const aboutText = "This is an offline demo of funda-cli. All listings are fictional sample data, and it runs entirely in your browser: no network access occurs."

func search(args []string) string {
	var city, cat string
	var areas []string
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) {
			return "error: missing value for " + args[i] + "\n" + searchUsage
		}
		switch args[i] {
		case "--city":
			city = args[i+1]
		case "--category":
			cat = strings.ToLower(args[i+1])
			if cat != "rent" && cat != "buy" {
				return fmt.Sprintf("error: invalid category %q\n%s", args[i+1], searchUsage)
			}
		case "--postcode":
			var err error
			if areas, err = model.ParsePostcodes(args[i+1]); err != nil {
				return "error: " + err.Error() + "\n" + searchUsage
			}
		default:
			return "error: unknown flag " + args[i] + "\n" + searchUsage
		}
	}
	var rows []game.Property
	for _, p := range properties {
		if city != "" && !strings.EqualFold(p.City, city) {
			continue
		}
		if cat != "" && p.Kind != cat {
			continue
		}
		if !model.MatchPostcode(postcodes[p.ID], areas) {
			continue
		}
		rows = append(rows, p)
	}
	if len(rows) == 0 {
		return "No listings found."
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	lines := make([]string, 0, len(rows)+1)
	lines = append(lines, fmt.Sprintf("%-6s %-10s %-8s %-5s %-12s %s", "ID", "City", "Postcode", "Kind", "Price", "Area"))
	for _, p := range rows {
		lines = append(lines, fmt.Sprintf("%-6s %-10s %-8s %-5s %-12s %.0f m2", p.ID, p.City, model.FormatPostcode(postcodes[p.ID]), p.Kind, euro(p), p.Area))
	}
	return strings.Join(lines, "\n")
}

func euro(p game.Property) string {
	s := "EUR " + strconv.FormatInt(p.Price, 10)
	if p.Kind == "rent" {
		s += "/mo"
	}
	return s
}

func show(args []string) string {
	if len(args) != 1 {
		return showUsage
	}
	p, ok := find(args[0])
	if !ok {
		return fmt.Sprintf("error: listing %q not found", args[0])
	}
	return strings.Join([]string{
		"Listing " + p.ID,
		"Address:      " + p.Address,
		"Postcode:     " + model.FormatPostcode(postcodes[p.ID]),
		"City:         " + p.City,
		"Kind:         " + p.Kind,
		"Price:        " + euro(p),
		fmt.Sprintf("Area:         %.0f m2", p.Area),
		fmt.Sprintf("Rooms:        %d", p.Rooms),
		"Energy label: " + p.Energy,
	}, "\n")
}

func guess(args []string) string {
	if len(args) != 2 {
		return guessUsage
	}
	g, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || g < 0 {
		return guessUsage
	}
	p, ok := find(args[0])
	if !ok {
		return fmt.Sprintf("error: listing %q not found", args[0])
	}
	return strings.Join([]string{
		fmt.Sprintf("Actual price: EUR %d", p.Price),
		fmt.Sprintf("Your guess:   EUR %d", g),
		fmt.Sprintf("Score: %d/1000", game.Score(p.Price, g)),
	}, "\n")
}

// notify previews the alert message the monitor would send for a listing,
// using the same formatter as funda check / funda watch.
func notify(args []string) string {
	if len(args) < 1 || len(args) > 2 {
		return notifyUsage
	}
	l, ok := listings[args[0]]
	if !ok {
		return fmt.Sprintf("error: listing %q not found", args[0])
	}
	event, key := "new_match", "0"
	if len(args) == 2 {
		switch strings.ToLower(args[1]) {
		case "new":
		case "reopened":
			event, key = "reopened", "1"
		case "price-drop", "drop":
			// Pretend the asking price was 5% higher, rounded to a tidy amount.
			step := 1000.0
			if l.Price < 10000 {
				step = 50
			}
			before := float64(int((l.Price*1.05)/step+0.999)) * step
			event, key = "price_drop", fmt.Sprintf("%.2f-to-%.2f", before, l.Price)
		default:
			return notifyUsage
		}
	}
	watch := "demo-rent"
	if l.TransactionType == "sale" {
		watch = "demo-buy"
	}
	return "Alert preview (sent via Telegram, email or webhook):\n\n" + alert.Format(watch, event, key, l, details[l.ID])
}
