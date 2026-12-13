package apply

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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
	s, err := FillScript(p, msg, map[string]map[string]string{"www.funda.nl": {"income": "</script>4500"}})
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
	start = strings.Index(s, "const saved = (") + len("const saved = (")
	end = strings.Index(s[start:], ")[location.hostname]") + start
	var saved map[string]map[string]string
	if err := json.Unmarshal([]byte(s[start:end]), &saved); err != nil || saved["www.funda.nl"]["income"] != "</script>4500" {
		t.Fatalf("embedded saved fields %v, %v", saved, err)
	}
	if !strings.Contains(s, Binding+"(JSON.stringify(") {
		t.Fatal("binding name not embedded")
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

func TestParseField(t *testing.T) {
	f, err := ParseField(`{"kind":"field","host":"WWW.Funda.nl ","field":"income","value":"4500"}`)
	if err != nil || f != (Field{Host: "www.funda.nl", Field: "income", Value: "4500"}) {
		t.Fatalf("ParseField = %+v, %v", f, err)
	}
	for _, bad := range []string{
		`not json`,
		`{"host":"a.nl","field":"income","value":"1"}`,
		`{"kind":"form","host":"a.nl","field":"income","value":"1"}`,
		`{"kind":"field","host":"","field":"income","value":"1"}`,
		`{"kind":"field","host":"a.nl","field":"","value":"1"}`,
		`{"kind":"field","host":"a.nl","field":"` + strings.Repeat("x", 101) + `","value":"1"}`,
		`{"kind":"field","host":"a.nl","field":"income","value":"` + strings.Repeat("x", 501) + `"}`,
	} {
		if _, err := ParseField(bad); err == nil {
			t.Errorf("ParseField(%.40q): expected error", bad)
		}
	}
}

func TestFieldsKeepsLastValueAndCaps(t *testing.T) {
	var c Fields
	c.Add(Field{Host: "a.nl", Field: "income", Value: "4000"})
	c.Add(Field{Host: "a.nl", Field: "income", Value: "4500"})
	c.Add(Field{Host: "b.nl", Field: "persons", Value: "2"})
	got := c.ByHost()
	if got["a.nl"]["income"] != "4500" || got["b.nl"]["persons"] != "2" || len(got) != 2 {
		t.Fatalf("ByHost = %v", got)
	}
	got["a.nl"]["income"] = "changed"
	if c.ByHost()["a.nl"]["income"] != "4500" {
		t.Fatal("ByHost must return a copy")
	}
	for i := 0; i < maxFields+10; i++ {
		c.Add(Field{Host: "c.nl", Field: "f" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26)), Value: "v"})
	}
	total := 0
	for _, fields := range c.ByHost() {
		total += len(fields)
	}
	if total != maxFields {
		t.Fatalf("held %d fields, want cap %d", total, maxFields)
	}
	c.Add(Field{Host: "a.nl", Field: "income", Value: "5000"})
	if c.ByHost()["a.nl"]["income"] != "5000" {
		t.Fatal("updating a held field must work at the cap")
	}
}

func TestParseFormReport(t *testing.T) {
	host, fields, ok := ParseFormReport(`{"kind":"form","host":"www.funda.nl","fields":"textarea||message|-|Wil je iets kwijt?|no-form"}`)
	if !ok || host != "www.funda.nl" || !strings.Contains(fields, "Wil je iets kwijt?") {
		t.Fatalf("ParseFormReport = %q, %q, %v", host, fields, ok)
	}
	for _, bad := range []string{`{"kind":"field","host":"a.nl","field":"x","value":"1"}`, `nope`, `{"kind":"form","fields":"` + strings.Repeat("x", 20001) + `"}`} {
		if _, _, ok := ParseFormReport(bad); ok {
			t.Errorf("ParseFormReport(%.40q) accepted", bad)
		}
	}
}

// TestNameRules checks the fill script's name rules in the order the script
// applies them: combined name fields get the full name, not the last name.
func TestNameRules(t *testing.T) {
	compile := func(p string) *regexp.Regexp { return regexp.MustCompile("(?i)" + p) }
	full, first, last, name := compile(fullNamePattern), compile(firstNamePattern), compile(lastNamePattern), compile(namePattern)
	classify := func(text string) string {
		switch {
		case full.MatchString(text):
			return "full"
		case first.MatchString(text):
			return "first"
		case last.MatchString(text):
			return "last"
		case name.MatchString(text):
			return "name"
		}
		return ""
	}
	for text, want := range map[string]string{
		"Voor- en achternaam": "full", "Voor en achternaam": "full", "Volledige naam": "full", "Naam": "name",
		"Full name": "full", "fullName": "full", "First and last name": "full", "Name": "name", "name": "name",
		"Voornaam": "first", "First name": "first", "firstName": "first", "given-name": "first",
		"Achternaam": "last", "Last name": "last", "Surname": "last", "family-name": "last",
		"Your name": "name", "E-mailadres": "", "Telefoonnummer": "",
	} {
		if got := classify(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	captcha := compile(captchaPattern)
	for _, s := range []string{"g-recaptcha-response", "h-captcha-response", "cf-turnstile-response", "captcha"} {
		if !captcha.MatchString(s) {
			t.Errorf("%q not treated as captcha", s)
		}
	}
	if captcha.MatchString("message") {
		t.Error("message treated as captcha")
	}
}
