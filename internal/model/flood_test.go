package model

import "testing"

func TestFloodKey(t *testing.T) {
	for _, tc := range []struct {
		l    Listing
		want string
	}{
		{Listing{PostalCode: "3011 ad", Latitude: 51.9, Longitude: 4.4}, "pc:3011AD"},
		{Listing{PostalCode: "3011", Latitude: 51.92283, Longitude: 4.47913}, "ll:51.9228,4.4791"},
		{Listing{Address: "Coolsingel 10", City: "Rotterdam"}, "q:coolsingel 10, rotterdam"},
		{Listing{City: "Rotterdam"}, ""},
	} {
		if got := FloodKey(tc.l); got != tc.want {
			t.Errorf("FloodKey(%+v) = %q, want %q", tc.l, got, tc.want)
		}
	}
}

func TestFloodSummary(t *testing.T) {
	for _, tc := range []struct {
		r    FloodRisk
		want string
	}{
		{FloodRisk{Found: true, MaxDepth: 0.64, Depths: []float64{0, 0, 0, 0, 0.64}}, "up to 0.6 m if flood defences fail (extremely low probability)"},
		{FloodRisk{Found: true, MaxDepth: 0.5}, "up to 0.5 m if flood defences fail"},
		{FloodRisk{Found: true, MaxDepth: 0.03, Depths: []float64{0.03, 0, 0, 0, 0}}, "up to 0.1 m if flood defences fail (high probability)"},
		{FloodRisk{Found: true}, "stays dry, even if flood defences fail"},
		{FloodRisk{}, "unknown (location not found)"},
	} {
		if got := tc.r.Summary(); got != tc.want {
			t.Errorf("Summary(%+v) = %q, want %q", tc.r, got, tc.want)
		}
	}
}
