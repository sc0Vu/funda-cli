package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedUpToDate(t *testing.T) {
	for _, p := range pairs {
		dark, err := os.ReadFile(filepath.Join("..", "..", "site", p[0]))
		if err != nil {
			t.Fatal(err)
		}
		light, err := os.ReadFile(filepath.Join("..", "..", "site", p[1]))
		if err != nil {
			t.Fatal(err)
		}
		if string(light) != Light(string(dark), p[0]) {
			t.Errorf("site/%s is stale: run go run ./scripts/sitetheme", p[1])
		}
	}
}

func TestLight(t *testing.T) {
	got := Light(":root{color-scheme:dark;--bg:#090d13;--text:#f4f7f6;--lime:#c7ff72}.x{box-shadow:0 2px 8px #0008;color:rgba(255,255,255,.5)}", "x.css")
	for _, want := range []string{"color-scheme:light", "--bg:#ecf0f6", "--text:#080b0a", "--lime:#487800", "#00000036"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "--lime:#c7ff72") {
		t.Error("accent unchanged")
	}
}
