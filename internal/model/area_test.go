package model

import "testing"

func TestAreaSummary(t *testing.T) {
	a := AreaInfo{Found: true, Safety: 2, Livability: 9, Residents: 2515, CrimeFrom: "2025-12", CrimeTo: "2026-11", Crimes: 909, Burglaries: 3, AvgWOZ: 589000, RentedPct: 75}
	want := "safety 2/9 (well below average) · livability 9/9 (excellent) · 361.4 crimes per 1,000 residents a year, 3 burglaries · avg WOZ €589k · 75% rented"
	if got := a.Summary(); got != want {
		t.Errorf("summary:\n got %s\nwant %s", got, want)
	}
	// Without residents the count is shown as is.
	b := AreaInfo{Found: true, CrimeTo: "2026-11", Crimes: 40, Burglaries: 1}
	if got := b.Summary(); got != "40 crimes a year, 1 burglaries" {
		t.Errorf("no residents: %s", got)
	}
	if got := (AreaInfo{}).Summary(); got != "unknown (location not found)" {
		t.Errorf("not found: %s", got)
	}
	if got := (AreaInfo{Found: true}).Summary(); got != "no area data for this location" {
		t.Errorf("empty: %s", got)
	}
	for class, want := range map[int]string{0: "unknown", 1: "well below average", 4: "below average", 5: "average", 7: "above average", 9: "well above average"} {
		if got := DimensionLabel(class); got != want {
			t.Errorf("DimensionLabel(%d) = %q", class, got)
		}
	}
	if LivabilityLabel(1) != "very poor" || LivabilityLabel(9) != "excellent" || LivabilityLabel(10) != "unknown" {
		t.Error("LivabilityLabel")
	}
}
