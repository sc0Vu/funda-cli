package monitor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadMultipleWatches(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.json")
	data := `{"providers":{"tg":{"type":"telegram"}},"watches":[{"name":"one","source":"funda","city":"utrecht","category":"buy","notify":["tg"]},{"name":"two","source":"mvgm","city":"utrecht","category":"rent","notify":["tg"]}]}`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Watches) != 2 || c.Interval != "10m" {
		t.Fatalf("unexpected config: %+v", c)
	}
}
func TestLoadRejectsUnknownProvider(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.json")
	data := `{"watches":[{"name":"one","source":"funda","city":"utrecht","category":"buy","notify":["missing"]}]}`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestLoadNormalizesPostcodes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.json")
	data := `{"providers":{"tg":{"type":"telegram"}},"watches":[{"name":"one","source":"funda","city":"utrecht","category":"buy","postcodes":["3511 ab","3584","1181 - 1189"],"notify":["tg"]}]}`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Watches[0].Postcodes; len(got) != 3 || got[0] != "3511AB" || got[1] != "3584" || got[2] != "1181-1189" {
		t.Fatalf("unexpected postcodes: %v", got)
	}
}

func TestLoadRejectsInvalidPostcode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.json")
	data := `{"providers":{"tg":{"type":"telegram"}},"watches":[{"name":"one","source":"funda","city":"utrecht","category":"buy","postcodes":["utrecht"],"notify":["tg"]}]}`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected invalid postcode error")
	}
}

func TestLoadMergesCities(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.json")
	data := `{"providers":{"tg":{"type":"telegram"}},"watches":[{"name":"one","source":"funda","city":"Utrecht","cities":["amstelveen"," utrecht ","Diemen"],"category":"rent","notify":["tg"]}]}`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Watches[0].Cities; strings.Join(got, ",") != "utrecht,amstelveen,diemen" {
		t.Fatalf("unexpected cities: %v", got)
	}
}

func TestLoadRequiresCity(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.json")
	data := `{"providers":{"tg":{"type":"telegram"}},"watches":[{"name":"one","source":"funda","category":"rent","postcodes":["3511"],"notify":["tg"]}]}`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected missing city error")
	}
}

func TestLoadYAML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.yaml")
	data := `interval: 15m
providers:
  tg:
    type: telegram
    token_env: TELEGRAM_BOT_TOKEN
    chat_id_env: TELEGRAM_CHAT_ID
watches:
  - name: amsterdam-area
    source: funda
    cities: [amstelveen, diemen, weesp]
    category: rent
    max_price: 2000
    postcodes:
      - "1181-1189"
      - 1111-1113
      - 1115
      - "1381-1384"
    notify: [tg]
`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	w := c.Watches[0]
	if c.Interval != "15m" || c.Providers["tg"].TokenEnv != "TELEGRAM_BOT_TOKEN" || w.MaxPrice != 2000 {
		t.Fatalf("unexpected config: %+v", c)
	}
	if strings.Join(w.Cities, ",") != "amstelveen,diemen,weesp" {
		t.Fatalf("cities: %v", w.Cities)
	}
	if strings.Join(w.Postcodes, ",") != "1181-1189,1111-1113,1115,1381-1384" {
		t.Fatalf("postcodes: %v", w.Postcodes)
	}
}

func TestLoadYAMLSyntaxError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.yml")
	if err := os.WriteFile(p, []byte("watches: [\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Fatal("expected YAML parse error")
	}
}

func TestDefaultPath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("FUNDA_CONFIG", "")
	if got := DefaultPath(); got != "monitor.json" {
		t.Fatalf("empty dir: %q", got)
	}
	if err := os.WriteFile("monitor.yml", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := DefaultPath(); got != "monitor.yml" {
		t.Fatalf("yml: %q", got)
	}
	if err := os.WriteFile("monitor.json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := DefaultPath(); got != "monitor.json" {
		t.Fatalf("json first: %q", got)
	}
	t.Setenv("FUNDA_CONFIG", "/etc/funda/alerts.yaml")
	if got := DefaultPath(); got != "/etc/funda/alerts.yaml" {
		t.Fatalf("env: %q", got)
	}
}

func TestLoadNewSources(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.yaml")
	data := `providers:
  tg: {type: telegram}
watches:
  - {name: kn, source: kamernet, city: amsterdam, category: rent, notify: [tg]}
  - {name: ha, source: housinganywhere, city: utrecht, category: rent, notify: [tg]}
  - {name: vd, source: vesteda, city: utrecht, category: rent, notify: [tg]}
  - {name: cv, source: canvas, city: amsterdam, category: rent, notify: [tg]}
  - {name: od, source: ourdomain, city: amsterdam, category: rent, notify: [tg]}
`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(data, "source: vesteda, city: utrecht, category: rent", "source: vesteda, city: utrecht, category: buy", 1)
	if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "vesteda supports rent only") {
		t.Fatalf("expected category error, got %v", err)
	}
	for _, src := range []string{"canvas", "ourdomain"} {
		bad := strings.Replace(data, "source: "+src+", city: amsterdam, category: rent", "source: "+src+", city: amsterdam, category: buy", 1)
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), src+" supports rent only") {
			t.Fatalf("%s: expected category error, got %v", src, err)
		}
	}
	unknown := strings.Replace(data, "source: kamernet", "source: pararius", 1)
	if err := os.WriteFile(p, []byte(unknown), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "unknown source") {
		t.Fatalf("expected unknown source error, got %v", err)
	}
}

func TestLoadApplyProfile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "monitor.yaml")
	data := "apply:\n  name: Sam de Vries\n  email: sam@example.org\n  phone: \"0612345678\"\n  message: |\n    Hello, I would like to view {address}.\n"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Apply == nil || c.Apply.Name != "Sam de Vries" || c.Apply.Phone != "0612345678" || !strings.Contains(c.Apply.Message, "{address}") {
		t.Fatalf("apply %+v", c.Apply)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"apply":{"name":"Sam","message":"Hi"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "email") {
		t.Fatalf("expected email error, got %v", err)
	}
	none := filepath.Join(dir, "none.json")
	if err := os.WriteFile(none, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(none); err != nil || c.Apply != nil {
		t.Fatalf("apply is optional: %+v, %v", c.Apply, err)
	}
}

func TestLoadRejectsNonPositiveDurations(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.yaml")
	for _, bad := range []string{"interval: 0s", "interval: -5m", "refresh_after: -1m", "refresh_after: 0s"} {
		data := bad + "\nproviders:\n  tg: {type: telegram}\nwatches:\n  - {name: w, source: funda, city: utrecht, category: rent, notify: [tg]}\n"
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "must be positive") {
			t.Errorf("%s: got %v", bad, err)
		}
	}
}

func TestLoadAutoApply(t *testing.T) {
	p := filepath.Join(t.TempDir(), "monitor.yaml")
	data := `providers:
  tg: {type: telegram}
watches:
  - {name: m, source: mvgm, city: utrecht, category: rent, notify: [tg], auto_apply: true}
`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Watches[0].AutoApply {
		t.Error("auto_apply not read")
	}
	bad := strings.Replace(data, "source: mvgm", "source: funda", 1)
	if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "auto_apply is not supported for funda") {
		t.Fatalf("expected auto_apply error, got %v", err)
	}
}

func TestLoadMaxFloodDepth(t *testing.T) {
	load := func(extra string) (Config, error) {
		p := filepath.Join(t.TempDir(), "monitor.yaml")
		data := "providers: {tg: {type: telegram}}\nwatches:\n  - {name: one, source: funda, city: utrecht, category: buy, notify: [tg]" + extra + "}\n"
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	c, err := load("")
	if err != nil || c.Watches[0].MaxFloodDepth != nil || c.Watches[0].UsesFlood() {
		t.Fatalf("unset: %+v %v", c.Watches, err)
	}
	// 0 is a real filter (dry locations only), not "unset".
	c, err = load(", max_flood_depth: 0")
	if err != nil || c.Watches[0].MaxFloodDepth == nil || *c.Watches[0].MaxFloodDepth != 0 || !c.Watches[0].UsesFlood() {
		t.Fatalf("zero: %+v %v", c.Watches, err)
	}
	if _, err := load(", max_flood_depth: -1"); err == nil {
		t.Fatal("negative depth accepted")
	}
	if c.Watches[0].UsesArea() {
		t.Fatal("area on without min_safety or show_area")
	}
	c, err = load(", min_safety: 6")
	if err != nil || c.Watches[0].MinSafety == nil || *c.Watches[0].MinSafety != 6 || !c.Watches[0].UsesArea() {
		t.Fatalf("min_safety: %+v %v", c.Watches, err)
	}
	if c, err = load(", show_area: true"); err != nil || !c.Watches[0].UsesArea() || c.Watches[0].MinSafety != nil {
		t.Fatalf("show_area: %+v %v", c.Watches, err)
	}
	for _, bad := range []string{", min_safety: 0", ", min_safety: 10"} {
		if _, err := load(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestLoadStatusCheck(t *testing.T) {
	dir := t.TempDir()
	load := func(body string) (Config, error) {
		p := filepath.Join(dir, "m.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}
	c, err := load("status_check:\n  cities: [Utrecht, ' amersfoort ', utrecht]\n")
	if err != nil {
		t.Fatal(err)
	}
	sc := c.StatusCheck
	if sc == nil || strings.Join(sc.Cities, ",") != "utrecht,amersfoort" || sc.Source != "all" || sc.Category != "rent" || sc.Limit != 50 || sc.MinAge() != 24*time.Hour {
		t.Fatalf("defaults: %+v", sc)
	}
	for _, bad := range []string{
		"status_check: {cities: []}",
		"status_check: {cities: [utrecht], category: rentals}",
		"status_check: {cities: [utrecht], source: nosuch}",
		"status_check: {cities: [utrecht], limit: -1}",
		"status_check: {cities: [utrecht], older_than: soon}",
	} {
		if _, err := load(bad + "\n"); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}
