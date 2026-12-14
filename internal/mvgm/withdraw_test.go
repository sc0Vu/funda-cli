package mvgm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const testListing = "https://ikwilhuren.nu/object/utrecht-3543eg-39-lloyd-webberhof-703f09ef368b25848f13b221cebd862e/"

func TestObjectHash(t *testing.T) {
	for in, want := range map[string]string{
		testListing: "703f09ef368b25848f13b221cebd862e",
		"utrecht-3543eg-39-lloyd-webberhof-703f09ef368b25848f13b221cebd862e": "703f09ef368b25848f13b221cebd862e",
		"/object/703f09ef368b25848f13b221cebd862e/":                          "703f09ef368b25848f13b221cebd862e",
		"https://www.funda.nl/detail/huur/utrecht/x/44609198/":               "",
	} {
		if got := ObjectHash(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// fakePage answers Withdraw's scripts: find returns state; clicks are
// recorded; after Yes the request is gone.
type fakePage struct {
	state            string
	clicks           []string
	dialogOpen, gone bool
}

func (p *fakePage) run(js string) (string, error) {
	switch {
	case strings.Contains(js, "readyState"):
		if p.gone {
			return `{"found":false,"login":false,"ready":true}`, nil
		}
		return p.state, nil
	case strings.Contains(js, "a.click()"):
		p.clicks = append(p.clicks, "trash")
		p.dialogOpen = true
		return "true", nil
	case strings.Contains(js, "dataConfirmModal.show") && strings.Contains(js, "String(!!"):
		if p.dialogOpen {
			return "true", nil
		}
		return "false", nil
	case strings.Contains(js, "button[type=submit]"):
		p.clicks = append(p.clicks, "yes")
		p.gone = true
		return "ok", nil
	}
	return "", errors.New("unexpected script")
}

const (
	stateInterest = `{"found":true,"label":"Remove your interest in Lloyd Webberhof 39","uuid":"8e196006e43bff988e46b6de7b4c34bf","inDraw":false,"login":false,"ready":true}`
	stateDraw     = `{"found":true,"label":"Remove your interest in CAB-Rondom 81","uuid":"50379538633eb0e31c10882aa28d06e7","inDraw":true,"login":false,"ready":true}`
)

func TestWithdraw(t *testing.T) {
	ctx := context.Background()
	yes := func(string) bool { return true }

	p := &fakePage{state: stateInterest}
	var asked string
	if err := Withdraw(ctx, testListing, false, p.run, func(d string) bool { asked = d; return true }); err != nil {
		t.Fatal(err)
	}
	if asked != "Remove your interest in Lloyd Webberhof 39" || strings.Join(p.clicks, ",") != "trash,yes" {
		t.Errorf("asked %q, clicks %v", asked, p.clicks)
	}

	// Declining clicks nothing.
	p = &fakePage{state: stateInterest}
	if err := Withdraw(ctx, testListing, false, p.run, func(string) bool { return false }); !errors.Is(err, errAborted) || len(p.clicks) != 0 {
		t.Errorf("declined: %v, clicks %v", err, p.clicks)
	}

	// A request in a draw is refused, and asks nothing, unless forced.
	p = &fakePage{state: stateDraw}
	if err := Withdraw(ctx, testListing, false, p.run, func(string) bool { t.Error("asked about a draw request"); return true }); err == nil || !strings.Contains(err.Error(), "draw") || len(p.clicks) != 0 {
		t.Errorf("draw: %v, clicks %v", err, p.clicks)
	}
	p = &fakePage{state: stateDraw}
	if err := Withdraw(ctx, testListing, true, p.run, yes); err != nil || len(p.clicks) != 2 {
		t.Errorf("forced draw: %v, clicks %v", err, p.clicks)
	}

	for name, state := range map[string]string{
		"not logged in": `{"found":false,"login":true,"ready":true}`,
		"not listed":    `{"found":false,"login":false,"ready":true}`,
		"no uuid":       `{"found":true,"label":"x","uuid":"","login":false,"ready":true}`,
	} {
		p = &fakePage{state: state}
		if err := Withdraw(ctx, testListing, false, p.run, yes); err == nil || len(p.clicks) != 0 {
			t.Errorf("%s: %v, clicks %v", name, err, p.clicks)
		}
	}
	if err := Withdraw(ctx, "https://www.funda.nl/x/1/", false, p.run, yes); err == nil {
		t.Error("non-MVGM listing accepted")
	}
}
