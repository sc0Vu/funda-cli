package mvgm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseCloses(t *testing.T) {
	now := time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)
	got := parseCloses("09:00 14-12", now)
	want := time.Date(2026, 12, 14, 9, 0, 0, 0, amsterdam)
	if !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// Early January: a draw that closed on 30 December was last year.
	jan := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	if got := parseCloses("17:30 30-12", jan); got.Year() != 2026 {
		t.Errorf("year: got %v", got)
	}
	if !parseCloses("soon", now).IsZero() {
		t.Error("parsed junk")
	}
}

func TestReqLost(t *testing.T) {
	closed := time.Date(2026, 12, 14, 9, 0, 0, 0, amsterdam)
	now := closed.Add(30 * time.Hour)
	for _, tc := range []struct {
		r    Req
		lost bool
	}{
		{Req{Stage: StageRequest, ClosesAt: closed}, true},
		{Req{Stage: StageRequest, ClosesAt: closed.Add(10 * time.Hour)}, false}, // within grace
		{Req{Stage: StageRequest}, false},                                       // no draw date
		{Req{Stage: "uitnodiging", ClosesAt: closed}, false},                    // invited
		{Req{Stage: StageInterest, ClosesAt: closed}, false},
	} {
		if got := tc.r.Lost(now, 24*time.Hour); got != tc.lost {
			t.Errorf("%+v: lost=%v, want %v", tc.r, got, tc.lost)
		}
	}
	if (Req{Stage: StageInterest}).Open() || !(Req{Stage: "uitnodiging"}).Open() {
		t.Error("Open")
	}
}

// fakeSite plays /mijnwoning/ and the 4-step form for AutoApply.
type fakeSite struct {
	url      string
	requests []Req
	step     int    // index into steps while on the form
	stuckAt  string // step that does not advance
	refused  string // the form redirects away with this alert
	popular  string // the object page's "many viewing requests" text
	sent     bool
	ticked   bool
	noBox    bool // the declaration lacks the listing's checkbox
	modal    bool
	removed  []string
}

// withdraw plays Withdraw's scripts on /mijnwoning/.
func (f *fakeSite) withdraw(js string) (string, bool) {
	switch {
	case strings.Contains(js, "verwijderkandidatuur") && strings.Contains(js, "inDraw"):
		for _, r := range f.requests {
			if r.Hash != "" && strings.Contains(js, `includes('`+r.Hash+`')`) {
				return `{"found":true,"label":"x","uuid":"u` + r.Hash + `","inDraw":true,"login":false,"ready":true}`, true
			}
		}
		return `{"found":false,"login":false,"ready":true}`, true
	case strings.Contains(js, "a.click()"):
		f.modal = true
		return "true", true
	case strings.Contains(js, "dataConfirmModal.show") && strings.Contains(js, "String(!!"):
		return map[bool]string{true: "true", false: "false"}[f.modal], true
	case f.modal && strings.Contains(js, "button[type=submit]"):
		f.modal = false
		for i, r := range f.requests {
			if strings.Contains(js, "u"+r.Hash) {
				f.removed = append(f.removed, r.Hash)
				f.requests = append(f.requests[:i], f.requests[i+1:]...)
				break
			}
		}
		return "ok", true
	}
	return "", false
}

func (f *fakeSite) nav(u string) error {
	f.url = u
	f.step = 0
	return nil
}

func (f *fakeSite) run(js string) (string, error) {
	if out, ok := f.withdraw(js); ok {
		return out, nil
	}
	switch {
	case strings.Contains(js, "many viewing requests|"):
		b, _ := json.Marshal(map[string]any{"login": false, "ready": true, "popular": f.popular})
		return string(b), nil
	case strings.Contains(js, "requests: out"):
		b, _ := json.Marshal(map[string]any{"login": false, "ready": true, "requests": f.requests})
		return string(b), nil
	case strings.Contains(js, "#naw, #woonwerk"):
		st := map[string]any{"ready": true, "step": "", "errors": []string{}}
		if f.refused != "" && strings.Contains(f.url, "/bezichtigingsaanvraag/") {
			st["refused"] = f.refused
			b, _ := json.Marshal(st)
			return string(b), nil
		}
		switch {
		case f.sent:
			st["done"] = true
		case f.step < len(steps):
			st["step"] = steps[f.step]
		}
		if f.stuckAt != "" && f.step < len(steps) && steps[f.step] == f.stuckAt {
			st["errors"] = []string{"This field is required"}
		}
		b, _ := json.Marshal(st)
		return string(b), nil
	case strings.Contains(js, "#verklaring input[type=checkbox]"):
		if f.noBox {
			return "false", nil
		}
		f.ticked = strings.Contains(js, `name="obj703f09ef368b25848f13b221cebd862e"`)
		return "true", nil
	case strings.Contains(js, "button[type=submit]"):
		if steps[f.step] == f.stuckAt {
			return "ok", nil
		}
		if steps[f.step] == "verklaring" {
			f.sent = true
			f.requests = append(f.requests, Req{Hash: "703f09ef368b25848f13b221cebd862e", Stage: StageRequest})
		}
		f.step++
		return "ok", nil
	}
	return "", errors.New("unexpected script")
}

const deadHash = "deaddeaddeaddeaddeaddeaddeaddead"

func noLog(string, ...any) {}

func TestAutoApply(t *testing.T) {
	stepPause = 0
	ctx := context.Background()

	// An open request: its deadline (as MVGM shows it) is two days ahead.
	open := time.Now().In(amsterdam).Add(48 * time.Hour).Format("15:04 2-1")
	site := &fakeSite{requests: []Req{{Hash: "aaaa", Stage: StageRequest, Closes: open}}}
	res, err := AutoApply(ctx, testListing, false, 24*time.Hour, site.nav, site.run, noLog)
	if err != nil || !res.Sent || !site.ticked || res.Open != 1 {
		t.Fatalf("send: res=%+v err=%v ticked=%v", res, err, site.ticked)
	}
	if !strings.Contains(site.url, "/mijnwoning/?lang=en") {
		t.Errorf("did not verify on mijnwoning in English: %s", site.url)
	}

	dry := &fakeSite{}
	if res, err := AutoApply(ctx, testListing, true, time.Hour, dry.nav, dry.run, noLog); err != nil || res.Sent || dry.sent {
		t.Errorf("dry run sent: %+v %v", res, err)
	}

	full := &fakeSite{}
	for i := 0; i < MaxOpen; i++ {
		full.requests = append(full.requests, Req{Hash: strings.Repeat("b", i+1), Stage: StageRequest})
	}
	if _, err := AutoApply(ctx, testListing, false, time.Hour, full.nav, full.run, noLog); !errors.Is(err, ErrSlotsFull) {
		t.Errorf("full: %v", err)
	}

	again := &fakeSite{requests: []Req{{Hash: "703f09ef368b25848f13b221cebd862e", Stage: StageRequest}}}
	if _, err := AutoApply(ctx, testListing, false, time.Hour, again.nav, again.run, noLog); !errors.Is(err, ErrAlreadyRequested) {
		t.Errorf("again: %v", err)
	}
	// An interest only (form opened, nothing sent) does not count.
	interest := &fakeSite{requests: []Req{{Hash: "703f09ef368b25848f13b221cebd862e", Stage: StageInterest}}}
	if res, err := AutoApply(ctx, testListing, false, time.Hour, interest.nav, interest.run, noLog); err != nil || !res.Sent {
		t.Errorf("interest: %+v %v", res, err)
	}

	// Five open, one a lost draw: it is removed, then the form is sent.
	lost := &fakeSite{requests: []Req{{Hash: deadHash, Stage: StageRequest, Closes: time.Now().In(amsterdam).Add(-72 * time.Hour).Format("15:04 2-1")}}}
	for i := 1; i < MaxOpen; i++ {
		lost.requests = append(lost.requests, Req{Hash: strings.Repeat("c", i), Stage: "uitnodiging"})
	}
	res, err = AutoApply(ctx, testListing, false, 24*time.Hour, lost.nav, lost.run, noLog)
	if err != nil || !res.Sent || len(res.Removed) != 1 || res.Removed[0].Hash != deadHash || strings.Join(lost.removed, ",") != deadHash {
		t.Errorf("lost draw: res=%+v err=%v removed=%v", res, err, lost.removed)
	}
	// A dry run removes nothing.
	lostDry := &fakeSite{requests: []Req{{Hash: deadHash, Stage: StageRequest, Closes: time.Now().In(amsterdam).Add(-72 * time.Hour).Format("15:04 2-1")}}}
	if _, err := AutoApply(ctx, testListing, true, 24*time.Hour, lostDry.nav, lostDry.run, noLog); err != nil || len(lostDry.removed) != 0 {
		t.Errorf("dry run removed: %v %v", lostDry.removed, err)
	}

	full1 := &fakeSite{requests: []Req{{Hash: "703f09ef368b25848f13b221cebd862e", Status: "There are currently no more viewings possible."}}}
	var fe FullError
	if _, err := AutoApply(ctx, testListing, false, time.Hour, full1.nav, full1.run, noLog); !errors.As(err, &fe) || full1.sent || len(full1.removed) != 1 {
		t.Errorf("full listing: %v, removed %v", err, full1.removed)
	}

	// Other cards that cannot get a viewing are removed; invited ones stay.
	const interestHash, fullHash, invitedHash = "11111111111111111111111111111111", "22222222222222222222222222222222", "33333333333333333333333333333333"
	tidy := &fakeSite{requests: []Req{{Hash: interestHash, Stage: StageInterest}, {Hash: fullHash, Status: "There are currently no more viewings possible."}, {Hash: invitedHash, Stage: "uitnodiging"}}}
	res, err = AutoApply(ctx, testListing, false, time.Hour, tidy.nav, tidy.run, noLog)
	if err != nil || !res.Sent || res.Open != 1 || strings.Join(tidy.removed, ",") != interestHash+","+fullHash {
		t.Errorf("tidy: res=%+v err=%v removed=%v", res, err, tidy.removed)
	}

	// A card without a status dot and without the "no more viewings"
	// text (layout changed?) stays; so does a card without a listing link.
	const oddHash = "44444444444444444444444444444444"
	odd := &fakeSite{requests: []Req{{Hash: oddHash, Status: "Your details have been received."}, {Stage: StageInterest, Label: "no link"}}}
	res, err = AutoApply(ctx, testListing, false, time.Hour, odd.nav, odd.run, noLog)
	if err != nil || !res.Sent || len(odd.removed) != 0 {
		t.Errorf("odd cards: res=%+v err=%v removed=%v", res, err, odd.removed)
	}

	// The declaration lacks the listing's checkbox: nothing is sent.
	nobox := &fakeSite{noBox: true}
	if _, err := AutoApply(ctx, testListing, false, time.Hour, nobox.nav, nobox.run, noLog); err == nil || !strings.Contains(err.Error(), "checkbox") || nobox.sent {
		t.Errorf("no checkbox: %v sent=%v", err, nobox.sent)
	}

	busy := &fakeSite{popular: "This house has many viewing requests. Increase you chance by selecting a different property."}
	var pe PopularError
	if _, err := AutoApply(ctx, testListing, false, time.Hour, busy.nav, busy.run, noLog); !errors.As(err, &pe) || busy.sent || strings.Contains(busy.url, "bezichtigingsaanvraag") {
		t.Errorf("popular: %v (url %s)", err, busy.url)
	}

	gone := &fakeSite{refused: "Het object is verhuurd onder voorbehoud, bezichtigingsaanvraag momenteel niet mogelijk"}
	var re RefusedError
	if _, err := AutoApply(ctx, testListing, false, time.Hour, gone.nav, gone.run, noLog); !errors.As(err, &re) || !strings.Contains(re.Message, "onder voorbehoud") {
		t.Errorf("refused: %v", err)
	}

	for _, err := range []error{PopularError{}, RefusedError{}, FullError{}, ErrAlreadyRequested} {
		var p interface{ Permanent() bool }
		if !errors.As(err, &p) || !p.Permanent() {
			t.Errorf("%T not permanent", err)
		}
	}
	if errors.As(ErrSlotsFull, new(interface{ Permanent() bool })) {
		t.Error("ErrSlotsFull must stay retryable")
	}

	stuck := &fakeSite{stuckAt: "documenten"}
	_, err = AutoApply(ctx, testListing, false, time.Hour, stuck.nav, stuck.run, noLog)
	if err == nil || !strings.Contains(err.Error(), "documenten needs your input: This field is required") || stuck.sent {
		t.Errorf("stuck: %v", err)
	}

	if _, err := AutoApply(ctx, "https://www.funda.nl/x/1/", false, time.Hour, stuck.nav, stuck.run, noLog); err == nil {
		t.Error("non-MVGM listing accepted")
	}
}
