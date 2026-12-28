// Package alert renders notification messages for matched listings. It is
// pure (no I/O) so the monitor and the offline browser demo share it.
package alert

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/sc0vu/funda-cli/internal/model"
)

// Format renders one alert message. Example:
//
//	🏠 New match · For rent (areas-rent)
//	Oudegracht 12
//	3511 AB Utrecht
//	€1,650/month · 62 m² · 2 bedrooms · energy label A
//	https://...
func Format(watchName, eventType, eventKey string, l model.Listing, d *model.RentalDetails) string {
	return FormatWith(watchName, eventType, eventKey, l, d, nil, nil)
}

// FormatWith is Format plus the listing's flood outlook when f is not nil,
// e.g. "🌊 Flood: up to 0.6 m if flood defences fail (extremely low
// probability)", and its area when a is not nil, e.g. "🏘 Neighbourhood:
// safety 6/9 (above average) · livability 7/9 (good) · ...".
func FormatWith(watchName, eventType, eventKey string, l model.Listing, d *model.RentalDetails, f *model.FloodRisk, a *model.AreaInfo) string {
	var b strings.Builder
	head := "🏠 " + eventLabel(eventType)
	if offer := offerLabel(l.TransactionType); offer != "" {
		head += " · " + offer
	}
	fmt.Fprintf(&b, "%s (%s)\n", head, watchName)
	if l.Address != "" {
		b.WriteString(l.Address + "\n")
	}
	location := titleCity(l.City)
	if l.PostalCode != "" {
		location = strings.TrimSpace(model.FormatPostcode(l.PostalCode) + " " + location)
	}
	if location != "" {
		b.WriteString(location + "\n")
	}
	var facts []string
	if l.Price > 0 {
		price := formatEuro(l.Price)
		if isRent(l.TransactionType) {
			price += "/month"
		}
		facts = append(facts, price)
	}
	if l.LivingArea > 0 {
		facts = append(facts, fmt.Sprintf("%.0f m²", l.LivingArea))
	}
	if l.Bedrooms > 0 {
		facts = append(facts, fmt.Sprintf("%d bedrooms", l.Bedrooms))
	}
	if label := strings.ToUpper(strings.TrimSpace(l.EnergyLabel)); label != "" {
		facts = append(facts, "energy label "+label)
	}
	if len(facts) > 0 {
		b.WriteString(strings.Join(facts, " · ") + "\n")
	}
	if eventType == "price_drop" {
		var before, after float64
		if _, err := fmt.Sscanf(eventKey, "%f-to-%f", &before, &after); err == nil && before > after {
			fmt.Fprintf(&b, "📉 Was %s, now %s\n", formatEuro(before), formatEuro(after))
		}
	}
	if d != nil && d.RequiredIncome > 0 {
		monthly := d.RequiredIncome / 12
		line := fmt.Sprintf("💶 Required income: %s/month gross (%s/yr", formatEuro(monthly), formatEuro(d.RequiredIncome))
		if l.Price > 0 && isRent(l.TransactionType) {
			line += fmt.Sprintf(", %s× rent", strconv.FormatFloat(math.Round(monthly/l.Price*10)/10, 'f', -1, 64))
		}
		b.WriteString(line + ")\n")
	}
	if d != nil {
		if d.HasDrawing {
			b.WriteString("📐 Drawing: yes\n")
			if len(d.DrawingURLs) > 0 {
				b.WriteString("📐 " + d.DrawingURLs[0] + "\n")
			}
		} else if l.Source == "mvgm" {
			// Only MVGM pages are checked for floor plans; other sources
			// would always look like "no".
			b.WriteString("📐 Drawing: no\n")
		}
	}
	if f != nil && f.Found {
		b.WriteString("🌊 Flood: " + f.Summary() + "\n")
	}
	if a != nil && a.Found {
		b.WriteString("🏘 Neighbourhood: " + a.Summary() + "\n")
	}
	b.WriteString(l.URL)
	return b.String()
}

func eventLabel(eventType string) string {
	switch eventType {
	case "new_match":
		return "New match"
	case "reopened":
		return "Back on the market"
	case "price_drop":
		return "Price drop"
	case "auto_applied":
		return "Applied automatically"
	case "auto_apply_skipped":
		return "Not applied automatically"
	case "auto_apply_failed":
		return "Automatic application failed"
	}
	return eventType
}

func isRent(transactionType string) bool {
	t := strings.ToLower(transactionType)
	return t == "rent" || t == "rental" || t == "huur"
}

func offerLabel(transactionType string) string {
	switch strings.ToLower(transactionType) {
	case "rent", "rental", "huur":
		return "For rent"
	case "buy", "sale", "koop":
		return "For sale"
	case "newbuild", "nieuwbouw":
		return "New build"
	}
	return ""
}

// titleCity capitalizes URL-style city names: "den-haag" stays hyphenated
// but becomes "Den-Haag", "amstelveen" becomes "Amstelveen".
func titleCity(city string) string {
	r := []rune(strings.TrimSpace(city))
	upper := true
	for i, c := range r {
		if upper && c >= 'a' && c <= 'z' {
			r[i] = c - 'a' + 'A'
		}
		upper = c == ' ' || c == '-'
	}
	return string(r)
}

// formatEuro renders whole euros with thousands separators, e.g. €1,650.
func formatEuro(v float64) string {
	digits := strconv.FormatInt(int64(v+0.5), 10)
	var out []byte
	for i := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, digits[i])
	}
	return "€" + string(out)
}
