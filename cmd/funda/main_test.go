package main

import (
	"reflect"
	"testing"
)

func TestParseGlobalFlags(t *testing.T) {
	args, level, format, err := parseGlobalFlags([]string{"--log-level", "debug", "--log-format=json", "check", "--log-level", "x"}, "info", "text")
	if err != nil {
		t.Fatal(err)
	}
	if level != "debug" || format != "json" || !reflect.DeepEqual(args, []string{"check", "--log-level", "x"}) {
		t.Fatalf("got %v %q %q", args, level, format)
	}
	args, level, format, err = parseGlobalFlags([]string{"search"}, "warn", "")
	if err != nil || level != "warn" || format != "" || len(args) != 1 {
		t.Fatalf("env defaults: %v %q %q %v", args, level, format, err)
	}
	for _, bad := range [][]string{{"--log-level"}, {"--log-color", "x"}} {
		if _, _, _, err := parseGlobalFlags(bad, "", ""); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}
