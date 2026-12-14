package webdemo

import (
	"strings"
	"sync"
	"testing"
)

func TestHelpAbout(t *testing.T) {
	h := Exec("HELP")
	for _, c := range []string{"help", "about", "search", "show", "guess", "notify"} {
		if !strings.Contains(h, c) {
			t.Errorf("help missing %s", c)
		}
	}
	a := Exec("about")
	if !strings.Contains(a, "fictional") || !strings.Contains(a, "no network access") || strings.Contains(a, "\n") {
		t.Errorf("about = %q", a)
	}
}

func TestEmptyAndUnknown(t *testing.T) {
	if Exec("") != "" || Exec("  \t ") != "" {
		t.Error("expected empty")
	}
	if got := Exec("foo bar"); got != "unknown command: foo. Type 'help' for available commands." {
		t.Errorf("got %q", got)
	}
}

func TestSearch(t *testing.T) {
	all := strings.Split(Exec("search"), "\n")
	if len(all) != 9 {
		t.Fatalf("lines = %d", len(all))
	}
	u := Exec("search --city utrecht")
	if n := strings.Count(u, "Utrecht"); n != 3 {
		t.Errorf("utrecht rows = %d", n)
	}
	if strings.Contains(u, "Amsterdam") {
		t.Error("leak")
	}
	a := Exec("search --category rent --city AMSTERDAM")
	b := Exec("search --city amsterdam --category RENT")
	if a != b || strings.Count(a, "\n") != 2 || strings.Contains(a, "buy") {
		t.Errorf("a=%q b=%q", a, b)
	}
	if !(strings.Index(all[1], "1001") >= 0 && strings.Index(all[8], "1008") >= 0) {
		t.Error("not sorted")
	}
	if Exec("search --city Nowhere") != "No listings found." {
		t.Error("no match")
	}
	pc := Exec("search --postcode 3511-3512,1053")
	for _, id := range []string{"1001", "1002", "1008"} {
		if !strings.Contains(pc, id) {
			t.Errorf("postcode search missing %s: %q", id, pc)
		}
	}
	if strings.Count(pc, "\n") != 3 || !strings.Contains(pc, "3511 AB") {
		t.Errorf("postcode search = %q", pc)
	}
	if Exec("search --city rotterdam --postcode 3511") != "No listings found." {
		t.Error("postcode and city should combine")
	}
	for _, in := range []string{"search --category lease", "search --postcode xx", "search --postcode 1019-1011", "search --bogus x", "search --city", "search --category", "search city"} {
		got := Exec(in)
		if !strings.HasPrefix(got, "error: ") || !strings.HasSuffix(got, "usage: search [--city NAME] [--category rent|buy] [--postcode AREAS]") {
			t.Errorf("%s -> %q", in, got)
		}
	}
}

func TestShow(t *testing.T) {
	got := Exec("show 1001")
	for _, w := range []string{"Oudegracht 12", "3511 AB", "Utrecht", "buy", "525000", "85", "4", "B"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
	if Exec("show") != "usage: show ID" || Exec("show 1 2") != "usage: show ID" {
		t.Error("usage")
	}
	if Exec("show 9999") != `error: listing "9999" not found` {
		t.Error("not found")
	}
}

func TestGuess(t *testing.T) {
	got := Exec("guess 1001 525000")
	for _, w := range []string{"525000", "Score: 1000/1000"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
	if !strings.Contains(Exec("guess 1001 0"), "Score: 0/1000") {
		t.Error("zero guess")
	}
	for _, in := range []string{"guess", "guess 1001", "guess 1001 x", "guess 1001 -5", "guess 1001 1.5", "guess 1001 1 2"} {
		if Exec(in) != "guess ID PRICE" && Exec(in) != "usage: guess ID PRICE" {
			t.Errorf("%s -> %q", in, Exec(in))
		}
	}
	if Exec("guess 9999 100") != `error: listing "9999" not found` {
		t.Error("not found")
	}
}

func TestPlainAndConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, c := range []string{"help", "search", "show 1002", "guess 1002 1600"} {
				o := Exec(c)
				if strings.Contains(o, "\x1b") || strings.HasSuffix(o, "\n") || o != Exec(c) {
					t.Errorf("bad output for %s", c)
				}
			}
		}()
	}
	wg.Wait()
}

func TestNotify(t *testing.T) {
	got := Exec("notify 1002")
	want := "Alert preview (sent via Telegram, email or webhook):\n\n" +
		"🏠 New match · For rent (demo-rent)\nLange Nieuwstraat 5\n3512 PH Utrecht\n€1,650/month · 62 m² · 2 bedrooms · energy label C\n💶 Required income: €5,775/month gross (€69,300/yr, 3.5× rent)\nhttps://example.com/listing/1002"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := Exec("notify 1001 price-drop"); !strings.Contains(got, "🏠 Price drop · For sale (demo-buy)") || !strings.Contains(got, "📉 Was €552,000, now €525,000") {
		t.Errorf("price drop = %q", got)
	}
	if got := Exec("notify 1008 drop"); !strings.Contains(got, "📉 Was €1,350, now €1,250") {
		t.Errorf("rent drop = %q", got)
	}
	if got := Exec("NOTIFY 1006 reopened"); !strings.Contains(got, "Back on the market · For rent") {
		t.Errorf("reopened = %q", got)
	}
	for _, in := range []string{"notify", "notify 1001 soon", "notify 1 2 3"} {
		if got := Exec(in); got != "usage: notify ID [new|reopened|price-drop]" {
			t.Errorf("%s -> %q", in, got)
		}
	}
	if got := Exec("notify 9999"); got != `error: listing "9999" not found` {
		t.Errorf("not found = %q", got)
	}
}

func TestConfigToJSON(t *testing.T) {
	got := ConfigToJSON("watches:\n  - name: a\n    source: mvgm\n    max_price: 1600\n")
	if got != `{"value":{"watches":[{"max_price":1600,"name":"a","source":"mvgm"}]}}` {
		t.Errorf("got %s", got)
	}
	if got := ConfigToJSON("watches: [\n"); !strings.Contains(got, `"error"`) {
		t.Errorf("bad YAML accepted: %s", got)
	}
}

func TestPostcodes(t *testing.T) {
	if got := Postcodes("3511 ab, 1181-1189"); got != `{"value":["3511AB","1181-1189"]}` {
		t.Errorf("got %s", got)
	}
	if got := Postcodes("hello"); !strings.Contains(got, `"error"`) {
		t.Errorf("bad postcode accepted: %s", got)
	}
}
