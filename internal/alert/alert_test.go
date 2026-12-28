package alert

import (
	"strings"
	"testing"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestFormatListingMessage(t *testing.T) {
	mv := model.Listing{Source: "mvgm", TransactionType: "rent", Address: "A 1", City: "utrecht", Price: 1500, LivingArea: 60, Bedrooms: 2, URL: "http://x/l"}
	base := "🏠 New match · For rent (w)\nA 1\nUtrecht\n€1,500/month · 60 m² · 2 bedrooms\n"
	fd := mv
	fd.Source = "funda"
	pc := fd
	pc.PostalCode = "3511AB"
	pc.EnergyLabel = "a+"
	sale := fd
	sale.TransactionType = "buy"
	sale.City = "den-haag"
	sale.Price = 1250000
	sale.LivingArea = 0
	sale.Bedrooms = 0
	sale.EnergyLabel = "C"

	tests := []struct {
		name, event, key string
		l                model.Listing
		d                *model.RentalDetails
		want             string
	}{
		{"no details", "new_match", "0", mv, nil, base + "http://x/l"},
		{"drawing with url", "new_match", "0", mv, &model.RentalDetails{HasDrawing: true, DrawingURLs: []string{"http://d/1", "http://d/2"}}, base + "📐 Drawing: yes\n📐 http://d/1\nhttp://x/l"},
		{"drawing without url", "new_match", "0", mv, &model.RentalDetails{HasDrawing: true}, base + "📐 Drawing: yes\nhttp://x/l"},
		{"no drawing", "new_match", "0", mv, &model.RentalDetails{}, base + "📐 Drawing: no\nhttp://x/l"},
		{"funda without details", "new_match", "0", fd, nil, base + "http://x/l"},
		{"postcode shown", "new_match", "0", pc, nil, "🏠 New match · For rent (w)\nA 1\n3511 AB Utrecht\n€1,500/month · 60 m² · 2 bedrooms · energy label A+\nhttp://x/l"},
		{"sale, missing facts", "reopened", "1", sale, nil, "🏠 Back on the market · For sale (w)\nA 1\nDen-Haag\n€1,250,000 · energy label C\nhttp://x/l"},
		{"income requirement", "new_match", "0", mv, &model.RentalDetails{RequiredIncome: 63000}, base + "💶 Required income: €5,250/month gross (€63,000/yr, 3.5× rent)\n📐 Drawing: no\nhttp://x/l"},
		{"income on sale omits ratio", "new_match", "0", sale, &model.RentalDetails{RequiredIncome: 60000, HasDrawing: true}, "🏠 New match · For sale (w)\nA 1\nDen-Haag\n€1,250,000 · energy label C\n💶 Required income: €5,000/month gross (€60,000/yr)\n📐 Drawing: yes\nhttp://x/l"},
		{"no drawing line for other sources", "new_match", "0", fd, &model.RentalDetails{}, base + "http://x/l"},
		{"price drop", "price_drop", "1600.00-to-1500.00", fd, nil, "🏠 Price drop · For rent (w)\nA 1\nUtrecht\n€1,500/month · 60 m² · 2 bedrooms\n📉 Was €1,600, now €1,500\nhttp://x/l"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Format("w", tt.event, tt.key, tt.l, tt.d); got != tt.want {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestFormatWithFlood(t *testing.T) {
	l := model.Listing{Address: "Coolsingel 10", City: "rotterdam", URL: "https://example.org/x"}
	f := &model.FloodRisk{Found: true, MaxDepth: 0.64, Depths: []float64{0, 0, 0, 0, 0.64}}
	got := FormatWith("w", "new_match", "0", l, nil, f, nil)
	if !strings.HasSuffix(got, "🌊 Flood: up to 0.6 m if flood defences fail (extremely low probability)\nhttps://example.org/x") {
		t.Fatalf("message:\n%s", got)
	}
	if strings.Contains(Format("w", "new_match", "0", l, nil), "Flood") {
		t.Fatal("Format without flood data mentions flood")
	}
}
