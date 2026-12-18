package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestFloodCacheRoundTrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "flood.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, ok, err := s.Flood(ctx, "pc:3011AD"); err != nil || ok {
		t.Fatalf("empty cache: ok=%v err=%v", ok, err)
	}
	in := model.FloodRisk{Key: "pc:3011AD", Source: "liwo", Found: true, Latitude: 51.92, Longitude: 4.48, MaxDepth: 0.64, Depths: []float64{0, 0, 0, 0, 0.64}, CheckedAt: "2026-12-18T00:00:00Z"}
	if err := s.SaveFlood(ctx, in); err != nil {
		t.Fatal(err)
	}
	// A not-found location is cached too, and a second save replaces.
	if err := s.SaveFlood(ctx, model.FloodRisk{Key: "pc:1234AB", CheckedAt: "x"}); err != nil {
		t.Fatal(err)
	}
	in.MaxDepth = 0.7
	if err := s.SaveFlood(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Flood(ctx, "pc:3011AD")
	if err != nil || !ok || fmt.Sprint(got) != fmt.Sprint(in) {
		t.Fatalf("got %+v ok=%v err=%v, want %+v", got, ok, err, in)
	}
	miss, ok, err := s.Flood(ctx, "pc:1234AB")
	if err != nil || !ok || miss.Found || miss.Depths != nil {
		t.Fatalf("not-found row: %+v ok=%v err=%v", miss, ok, err)
	}
}
