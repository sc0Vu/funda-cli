package sources

import (
	"strings"
	"testing"
)

func TestRegistry(t *testing.T) {
	keys := Keys()
	if len(keys) < 2 || keys[0] != "funda" {
		t.Fatalf("keys = %v", keys)
	}
	for _, k := range keys {
		s, err := Get(strings.ToUpper(k))
		if err != nil || s.Key() != k {
			t.Fatalf("Get(%q) = %v, %v", k, s, err)
		}
		if len(s.Categories()) == 0 {
			t.Errorf("%s has no categories", k)
		}
	}
	if _, err := Get("nope"); err == nil || !strings.Contains(err.Error(), "funda") {
		t.Fatalf("unknown source error = %v", err)
	}
	m, _ := Get("mvgm")
	if !Supports(m, "rent") || Supports(m, "buy") || !Supports(m, "all") || !m.CityScoped() {
		t.Error("mvgm capabilities")
	}
	f, _ := Get("funda")
	if !Supports(f, "newbuild") || f.CityScoped() {
		t.Error("funda capabilities")
	}
}
