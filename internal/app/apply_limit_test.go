package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

type limitedSource struct{ fakeSource }

func (*limitedSource) ApplyLimit() (int, string, string) {
	return 2, "https://example.org/mine/", "keep pending ones"
}

func TestWarnApplyLimit(t *testing.T) {
	src := &limitedSource{fakeSource{key: "fakelimit"}}
	t.Cleanup(sources.Replace(src))
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, id := range []string{"a", "b", "c"} {
		r := model.ListingRef{Source: "fakelimit", ID: id, URL: "https://example.org/" + id, City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
		if err := s.UpsertRefs(ctx, []model.ListingRef{r}); err != nil {
			t.Fatal(err)
		}
	}
	record := func(id string) {
		if err := s.RecordApplication(ctx, "fakelimit", id, now); err != nil {
			t.Fatal(err)
		}
	}
	warn := func(id string) string {
		return string(captureStdout(t, func() error { return warnApplyLimit(ctx, s, "fakelimit", id) }))
	}
	record("a")
	if out := warn("c"); out != "" {
		t.Errorf("one open application warned: %q", out)
	}
	record("b")
	out := warn("c")
	if !strings.Contains(out, "allows 2 open applications") || !strings.Contains(out, "https://example.org/mine/") || !strings.Contains(out, "keep pending ones") {
		t.Errorf("warning: %q", out)
	}
	// Re-opening a listing already applied to does not count it twice.
	if out := warn("b"); out != "" {
		t.Errorf("listing already applied to warned: %q", out)
	}
	captureStdout(t, func() error { return runApplyRemove(ctx, s, []string{"--source", "fakelimit", "a"}) })
	if out := warn("c"); out != "" {
		t.Errorf("after remove: %q", out)
	}
	if err := runApplyRemove(ctx, s, []string{"--source", "fakelimit", "a"}); err == nil {
		t.Error("removing an unrecorded application should fail")
	}
	// Sources without a cap never warn.
	t.Cleanup(sources.Replace(&fakeSource{key: "fakefree"}))
	if out := captureStdout(t, func() error { return warnApplyLimit(ctx, s, "fakefree", "x") }); len(out) != 0 {
		t.Errorf("uncapped source warned: %q", out)
	}
}
