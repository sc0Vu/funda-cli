package apply

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestValidate(t *testing.T) {
	ok := Profile{Name: "Sam de Vries", Email: "sam@example.org", Message: "Hello"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Profile{
		{Email: "sam@example.org", Message: "Hi"},
		{Name: "Sam", Email: "not-an-email", Message: "Hi"},
		{Name: "Sam", Email: "sam@example.org", Message: "  "},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("expected error for %+v", bad)
		}
	}
}

func TestRender(t *testing.T) {
	p := Profile{Name: "Sam", Email: "sam@example.org", Phone: "0612345678",
		Message: "Dear landlord, I am {name} and would like to view {address}, {postcode} {city} for €{price} ({url}). {phone} {email} {unknown}"}
	l := model.Listing{Address: "Vaduzdijk 299", PostalCode: "3541AB", City: "Utrecht", Price: 1450, URL: "https://www.funda.nl/detail/huur/utrecht/x/1/"}
	want := "Dear landlord, I am Sam and would like to view Vaduzdijk 299, 3541 AB Utrecht for €1450 (https://www.funda.nl/detail/huur/utrecht/x/1/). 0612345678 sam@example.org {unknown}"
	if got := p.Render(l); got != want {
		t.Fatalf("Render:\n got %q\nwant %q", got, want)
	}
	if got := (Profile{Message: "€{price}"}).Render(model.Listing{}); got != "€" {
		t.Fatalf("unknown price: %q", got)
	}
}

func TestFillScriptEscapesValues(t *testing.T) {
	p := Profile{Name: "Sam de Vries", Email: "sam@example.org", Phone: "06"}
	msg := "line1\n</script><script>alert(1)</script> \"quoted\" `tick` ${x}"
	s, err := FillScript(p, msg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "__VALUES__") || strings.Contains(s, "</script>") {
		t.Fatalf("values not embedded safely: %s", s)
	}
	start := strings.Index(s, "const v = ") + len("const v = ")
	end := strings.Index(s[start:], ";\n") + start
	var v map[string]string
	if err := json.Unmarshal([]byte(s[start:end]), &v); err != nil {
		t.Fatalf("embedded values are not JSON: %v", err)
	}
	if v["message"] != msg || v["first"] != "Sam" || v["last"] != "de Vries" || v["email"] != "sam@example.org" {
		t.Fatalf("values %v", v)
	}
	if strings.Contains(s, ".submit(") || strings.Contains(s, "requestSubmit") || strings.Contains(s, ".click(") {
		t.Fatal("fill script must never submit or click")
	}
}

func TestProfileDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	t.Setenv("FUNDA_BROWSER_PROFILE", dir)
	got, err := ProfileDir()
	if err != nil || got != dir {
		t.Fatalf("ProfileDir = %q, %v", got, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v, want 0700", info.Mode().Perm())
	}
}
