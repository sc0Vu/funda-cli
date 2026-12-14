package ourdomain

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sc0vu/funda-cli/internal/model"
)

const testUnit = "https://ourdomain-amsterdam-bullewijk.presendoo.app/units/2674b367-5fed-4502-8cea-a4fead00cc4c"

// fakePresendoo answers AutoApply's scripts like the unit page.
type fakePresendoo struct {
	rented, invalid bool
	favourite       string
	filled          string
	option          string
	consent, sent   bool
}

func (f *fakePresendoo) run(js string) (string, error) {
	switch {
	case strings.Contains(js, "presendoo.favourites."):
		f.favourite = js
		return "ok", nil
	case strings.Contains(js, "Schrijf je in met jouw favorieten"):
		return "ok", nil
	case strings.Contains(js, "rented: /verhuurd/"):
		if f.rented {
			return `{"rented":true,"text":"Verhuurd Onder Voorbehoud Hondsrugweg 15 A1"}`, nil
		}
		return `{"rented":false,"text":"Beschikbaar Hondsrugweg 15 A1"}`, nil
	case strings.Contains(js, "'first_name', 'last_name', 'phone'"):
		f.filled = js
		return "ok", nil
	case strings.Contains(js, "[role=option]"):
		f.option = js
		return "ok", nil
	case strings.Contains(js, "p-toggleswitch-input"):
		f.consent = true
		return "ok", nil
	case strings.Contains(js, "=== 'Verzend'"):
		f.sent = true
		return "ok", nil
	case strings.Contains(js, "p-toast-message"):
		if f.invalid {
			return `{"done":false,"errors":["Telefoonnummer is ongeldig"]}`, nil
		}
		return `{"done":true,"toast":"Bedankt voor je inschrijving"}`, nil
	}
	return "", errors.New("unexpected script")
}

func TestPresendooAutoApply(t *testing.T) {
	presendooStepPause = 0
	ctx := context.Background()
	nav := func(string) error { return nil }
	noLog := func(string, ...any) {}
	who := model.Applicant{FirstName: "Sam", LastName: "de Vries", Email: "sam@example.org", Phone: "0612345678", Residence: "eu", Consent: true}
	var p interface{ Permanent() bool }

	f := &fakePresendoo{}
	if _, sent, err := (Source{}).AutoApply(ctx, who, testUnit, false, 0, nav, f.run, noLog); err != nil || !sent || !f.sent {
		t.Fatalf("send: sent=%v err=%v", sent, err)
	}
	if !strings.Contains(f.favourite, `"2674b367-5fed-4502-8cea-a4fead00cc4c"`) || !strings.Contains(f.filled, `"last_name":"de Vries"`) ||
		!strings.Contains(f.option, "[1]") || !f.consent {
		t.Errorf("favourite %q, filled %q, option %q, consent %v", f.favourite, f.filled, f.option, f.consent)
	}

	dry := &fakePresendoo{}
	if _, sent, err := (Source{}).AutoApply(ctx, who, testUnit, true, 0, nav, dry.run, noLog); err != nil || sent || dry.sent || !dry.consent {
		t.Errorf("dry run: sent=%v err=%v pressed=%v", sent, err, dry.sent)
	}

	rented := &fakePresendoo{rented: true}
	if _, _, err := (Source{}).AutoApply(ctx, who, testUnit, false, 0, nav, rented.run, noLog); !errors.As(err, &p) || rented.sent {
		t.Errorf("rented: %v", err)
	}

	bad := &fakePresendoo{invalid: true}
	if _, sent, err := (Source{}).AutoApply(ctx, who, testUnit, false, 0, nav, bad.run, noLog); err == nil || sent || !strings.Contains(err.Error(), "Telefoonnummer is ongeldig") || errors.As(err, &p) {
		t.Errorf("invalid: sent=%v err=%v", sent, err)
	}

	for name, w := range map[string]model.Applicant{
		"no consent":   {FirstName: "Sam", LastName: "V", Email: "s@x.nl", Residence: "nl"},
		"no residence": {FirstName: "Sam", LastName: "V", Email: "s@x.nl", Consent: true},
		"no email":     {FirstName: "Sam", LastName: "V", Residence: "nl", Consent: true},
	} {
		f := &fakePresendoo{}
		if _, _, err := (Source{}).AutoApply(ctx, w, testUnit, false, 0, nav, f.run, noLog); !errors.As(err, &p) || f.favourite != "" {
			t.Errorf("%s: %v (touched page: %v)", name, err, f.favourite != "")
		}
	}
	if _, _, err := (Source{}).AutoApply(ctx, who, "https://www.thisisourdomain.nl/amsterdam-diemen-apartments/x", false, 0, nav, f.run, noLog); !errors.As(err, &p) {
		t.Errorf("non-Presendoo listing: %v", err)
	}
}
