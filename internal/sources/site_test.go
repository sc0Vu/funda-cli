package sources

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// The site's watch editor lists sources, their categories and whether
// they apply automatically; it must match the registry.
func TestWatchEditorSources(t *testing.T) {
	b, err := os.ReadFile("../../site/watch-editor.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	start, end := strings.Index(s, "// SOURCES-BEGIN"), strings.Index(s, "// SOURCES-END")
	if start < 0 || end < start {
		t.Fatal("SOURCES-BEGIN/END markers not found")
	}
	block := s[start:end]
	block = block[strings.Index(block, "{") : strings.LastIndex(block, "}")+1]
	var site map[string]struct {
		Categories []string `json:"categories"`
		AutoApply  bool     `json:"auto_apply"`
	}
	if err := json.Unmarshal([]byte(block), &site); err != nil {
		t.Fatalf("SOURCES is not JSON: %v", err)
	}
	keys := make([]string, 0, len(site))
	for k := range site {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := Keys()
	sort.Strings(want)
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("site sources %v, registry %v", keys, want)
	}
	for _, k := range want {
		src, _ := Get(k)
		_, auto := src.(AutoApplier)
		if got := site[k]; !reflect.DeepEqual(got.Categories, src.Categories()) || got.AutoApply != auto {
			t.Errorf("%s: site %+v, registry categories %v auto_apply %v", k, got, src.Categories(), auto)
		}
	}
}
