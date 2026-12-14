package apply

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/sc0vu/funda-cli/internal/browser"
)

// TestFillScriptInChrome runs the fill script in a real Chrome window
// against a local form. It needs Chrome and a display, so it runs only with
// FUNDA_BROWSER_TEST=1.
func TestFillScriptInChrome(t *testing.T) {
	if os.Getenv("FUNDA_BROWSER_TEST") != "1" {
		t.Skip("set FUNDA_BROWSER_TEST=1 to open a real Chrome window")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><input id="search" name="q"><textarea id="g-recaptcha-response" name="g-recaptcha-response" style="display:none"></textarea><div id="slot"></div>
<div id="contact"><label for="msg">Wil je iets kwijt aan de makelaar?</label><textarea id="msg"></textarea>
<label for="fn">Voor- en achternaam</label><input id="fn" type="text">
<label for="em">E-mailadres</label><input id="em" type="text"><label for="tel">Telefoonnummer</label><input id="tel" type="text"></div>
<form id="pd"><label for="pfn">Naam</label><input id="pfn" type="text"><label for="pln">Achternaam</label><input id="pln" type="text"></form>
<form id="mvgm"><label for="f1">First name</label><input id="f1" name="a_roepnaam"><label for="f2">Surname prefix</label><input id="f2" name="a_tussenvoegsel">
<label for="f3">Surname (family name) *</label><input id="f3" name="a_achternaam"><label for="f4">E-mail address of main tenant</label><input id="f4" name="a_email">
<label for="f5">First name</label><input id="f5" name="p_roepnaam"><label for="f6">E-mail address of co-tenant</label><input id="f6" name="p_email"></form>
<script>setTimeout(() => { for (const id of ['msg', 'em', 'tel']) document.getElementById(id).value = ''; }, 200);
setTimeout(() => { document.getElementById('slot').innerHTML = '<form>' +
 '<input name="firstName"><input name="lastName"><input type="email" name="emailAddress"><input type="tel" name="phone">' +
 '<input name="income"><select name="employment"><option value="">Kies</option><option value="temp">Tijdelijk</option><option value="permanent">Vast</option></select>' +
 '<input type="radio" name="persons" value="1"><input type="radio" name="persons" value="2">' +
 '<input type="checkbox" name="agree"><input name="household"><textarea name="body"></textarea></form>'; }, 300);</script>`))
	}))
	defer ts.Close()

	saved := map[string]map[string]string{"127.0.0.1": {"income": "4500", "employment": "permanent", "persons": "2", "agree": "on"}}
	script, err := FillScript(Profile{Name: "Sam de Vries", Email: "sam@example.org", Phone: "0612345678"}, "Hello", saved)
	if err != nil {
		t.Fatal(err)
	}
	var entered Fields
	reported := make(chan Field, 16)
	forms := make(chan string, 64)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := browser.Open(ctx, ts.URL, filepath.Join(t.TempDir(), "profile"), browser.Options{
		Script: script, World: World, Binding: Binding,
		OnBinding: func(p string) {
			if _, fields, ok := ParseFormReport(p); ok {
				forms <- fields
				return
			}
			if f, err := ParseField(p); err == nil {
				entered.Add(f)
				reported <- f
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	run := func(js string) string {
		t.Helper()
		v, err := chromedp.Run(s.Context(), chromedp.Evaluate[string](js))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err := chromedp.Do(s.Context(), chromedp.WaitVisible(chromedp.CSS(`textarea[name=body]`))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond) // past the reset at 200ms and a refill pass
	got := run(`JSON.stringify([...document.querySelectorAll('input,select,textarea')].map(e => (e.name || e.id) + '=' + (e.type === 'radio' || e.type === 'checkbox' ? e.value + ':' + e.checked : e.value)))`)
	// Only the first visible textarea gets the message; the hidden captcha
	// textarea and the later one stay empty.
	want := `["q=","g-recaptcha-response=","firstName=Sam","lastName=de Vries","emailAddress=sam@example.org","phone=0612345678","income=4500","employment=permanent","persons=1:false","persons=2:true","agree=on:false","household=","body=","msg=Hello","fn=Sam de Vries","em=sam@example.org","tel=0612345678","pfn=Sam","pln=de Vries","a_roepnaam=Sam","a_tussenvoegsel=","a_achternaam=de Vries","a_email=sam@example.org","p_roepnaam=","p_email="]`
	if got != want {
		t.Fatalf("filled form:\n got %s\nwant %s", got, want)
	}
	select {
	case f := <-reported:
		t.Fatalf("our own fills must not be reported, got %+v", f)
	default:
	}
	var last string
	for len(forms) > 0 {
		last = <-forms
	}
	if !strings.Contains(last, "textarea|textarea|-|msg|Wil je iets kwijt aan de makelaar?|no-form") || !strings.Contains(last, "input|email|emailAddress|-|-|form") || strings.Contains(last, "sam@example.org") {
		t.Fatalf("form report must list names and labels, never values:\n%s", last)
	}
	// A field the user cleared stays empty.
	if err := chromedp.Do(s.Context(), chromedp.SendKeys(chromedp.CSS(`input[name=firstName]`), strings.Repeat(kb.Backspace, 3))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if v := run(`document.querySelector('input[name=firstName]').value`); v != "" {
		t.Fatalf("user-cleared field refilled: %q", v)
	}
	if err := chromedp.Do(s.Context(), chromedp.SendKeys(chromedp.CSS(`input[name=household]`), "2 adults"), chromedp.Evaluate[chromedp.Void](`document.querySelector('input[name=household]').blur()`)); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-reported:
		if f != (Field{Host: "127.0.0.1", Field: "household", Value: "2 adults"}) {
			t.Fatalf("reported %+v", f)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("typed field not reported")
	}
}
