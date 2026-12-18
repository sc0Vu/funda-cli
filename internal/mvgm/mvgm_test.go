package mvgm

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/sc0vu/funda-cli/internal/client"
)

func TestParseCoordinate(t *testing.T) {
	body := `<script type="application/ld+json">{"geo":{"latitude":52.0907,"longitude":"5.1214"}}</script>`
	if got := parseCoordinate(latitudeRE, body); got != 52.0907 {
		t.Fatalf("latitude=%v", got)
	}
	if got := parseCoordinate(longitudeRE, body); got != 5.1214 {
		t.Fatalf("longitude=%v", got)
	}
}

func TestParseDrawing(t *testing.T) {
	tests := []struct {
		name string
		html string
		want []string
	}{
		{"img", `<h2>Plattegrond</h2><img src="https://cdn.example.com/plan.jpg"><h2>Kenmerken</h2>`, []string{"https://cdn.example.com/plan.jpg"}},
		{"pdf", `<h2>Plattegronden</h2><a href="https://x.nl/plan.PDF?v=1">Download</a>`, []string{"https://x.nl/plan.PDF?v=1"}},
		{"relative", `<h2>Floor plan</h2><img data-src="/media/a.png"><source srcset="//img.nl/b.webp 1x, /c.svg 2x">`,
			[]string{"https://ikwilhuren.nu/media/a.png", "https://img.nl/b.webp", "https://ikwilhuren.nu/c.svg"}},
		{"dedupe", `<h2>Plattegrond</h2><img src="/a.jpg"><a href="/a.jpg">x</a><img src="/a.jpg?x=1&amp;y=2"><img src="/b.jpg">`,
			[]string{"https://ikwilhuren.nu/a.jpg", "https://ikwilhuren.nu/a.jpg?x=1&y=2", "https://ikwilhuren.nu/b.jpg"}},
		{"label only", `<nav>Plattegrond</nav><p>Beschikbaar vanaf 1 maart Plattegrond Kenmerken</p><img src="/photo.jpg">`, nil},
		{"no word", `<img src="/photo.jpg"><p>Kenmerken</p>`, nil},
		{"outside section", `<h2>Plattegrond</h2><h2>Kenmerken</h2><img src="/photo.jpg">`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			has, got := parseDrawing(tc.html)
			if has != (len(tc.want) > 0) {
				t.Fatalf("has=%v", has)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("urls=%v want %v", got, tc.want)
			}
		})
	}
}

func TestPostcodeFromURL(t *testing.T) {
	cases := map[string]string{
		"https://ikwilhuren.nu/object/bilthoven-3722zc-118-spreeuwlaan-2cece795/":  "3722ZC",
		"https://ikwilhuren.nu/object/de-meern-3454ew-8-nyevelthof-782bca21fe6f7/": "3454EW",
		"https://ikwilhuren.nu/object/utrecht-centrum-appartement/":                "",
	}
	for raw, want := range cases {
		if got := postcodeFromURL(raw); got != want {
			t.Errorf("postcodeFromURL(%q) = %q want %q", raw, got, want)
		}
	}
}

func TestContactURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://ikwilhuren.nu/object/utrecht-3554bt-44-cornelis-roobolstraat-a488aa4cc068b9916a23582944e74efe/": "https://ikwilhuren.nu/bezichtigingsaanvraag/a488aa4cc068b9916a23582944e74efe/",
		"https://ikwilhuren.nu/object/x-a488aa4cc068b9916a23582944e74efe":                                        "https://ikwilhuren.nu/bezichtigingsaanvraag/a488aa4cc068b9916a23582944e74efe/",
		"https://ikwilhuren.nu/huurwoningen/utrecht/":                                                            "",
		"https://ikwilhuren.nu/object/no-hash/":                                                                  "",
	} {
		if got := ContactURL(in); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestCheckObjectPage(t *testing.T) {
	if err := checkObjectPage("https://ikwilhuren.nu/object/utrecht-3521ah-17-x/"); err != nil {
		t.Fatalf("object page: %v", err)
	}
	err := checkObjectPage("https://ikwilhuren.nu/aanbod/")
	var he *client.HTTPStatusError
	if !errors.As(err, &he) || he.Code != http.StatusGone {
		t.Fatalf("redirect to overview: %v, want 410", err)
	}
}

func TestStatusAndAddressGereserveerd(t *testing.T) {
	text := normalizeText(`<h1>Gereserveerd: Vredenburgplein 18, utrecht</h1><dl><dt>Status</dt><dd>Gereserveerd</dd><dt>Beschikbaar vanaf</dt></dl>`)
	if m := statusRE.FindStringSubmatch(text); len(m) < 2 || m[1] != "Gereserveerd" {
		t.Fatalf("status: %v in %q", m, text)
	}
	if m := addressRE.FindStringSubmatch(text); len(m) < 2 || m[1] != "Vredenburgplein 18" {
		t.Fatalf("address: %v in %q", m, text)
	}
}
