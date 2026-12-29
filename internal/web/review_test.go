package web

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"huginn/internal/review"
)

func TestReviewAPI(t *testing.T) {
	hs := newHistory(t)
	_, ts := hs.server(t, false) // reviews do not wait for the index

	// The branch checked out, feature/min, into master by default.
	var rv reviewJSON
	if code := get(t, ts, "/api/review?path=util", &rv); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if rv.Head != "HEAD" || rv.HeadHash != hs.last || rv.Target != "master" || rv.MergeBase != hs.sig || rv.Commits != 1 {
		t.Errorf("review of %s (%s) into %s from %s, %d commits", rv.Head, rv.HeadHash, rv.Target, rv.MergeBase, rv.Commits)
	}
	if !slices.Equal(rv.Scope, []string{"util"}) || rv.Module != "example.com/shop" {
		t.Errorf("scope %q, module %q", rv.Scope, rv.Module)
	}
	if len(rv.Changes) != 1 || rv.Changes[0].Name != "util.Min" || rv.Changes[0].Kind != "added" {
		t.Errorf("changes = %+v", rv.Changes)
	}
	// It is on the checklist, whose lists the page always gets.
	if c := rv.Checklist; c == nil || len(c.Stack) == 0 || len(c.Packages) != 1 || len(c.Changes) != 1 || c.Changes[0].Diff == nil || c.Files == nil {
		t.Errorf("checklist = %+v", c)
	} else if p := c.Packages[0]; p.Package != "example.com/shop/util" || len(p.First)+len(p.Rest) != 1 || p.Rest == nil || p.Tests == nil || p.Notes == nil || p.Outside == nil {
		t.Errorf("part = %+v", p)
	}
	// The new function's flow is an outline.
	if p := rv.Paths; len(p) != 1 || p[0].Kind != "new" || p[0].Verdict != "1 decision · 2 ways out" ||
		len(p[0].Hunks) != 1 || len(p[0].Hunks[0].Steps) != 2 || p[0].Hunks[0].Steps[0].Text != "if a < b → return a" || p[0].Exits == nil {
		t.Errorf("paths = %+v", p)
	}
	// util has no struct type, so there is no matrix to show, but the
	// page always gets the list.
	if rv.Types == nil || len(rv.Types) != 0 {
		t.Errorf("types = %+v, want an empty list", rv.Types)
	}

	// The signature change of store.Open, reviewed as a merge request into
	// the first commit and limited to store: its caller in app is outside.
	rv = reviewJSON{}
	get(t, ts, "/api/review?head="+hs.sig+"&base="+hs.first+"&path=store", &rv)
	if rv.HeadName != hs.sig[:7] {
		t.Errorf("HeadName = %q", rv.HeadName)
	}
	if len(rv.Focus) == 0 || rv.Focus[0].Name != "store.Open" || rv.Focus[0].History != nil {
		t.Errorf("focus without an index = %+v", rv.Focus)
	}
	// It comes with the lines to read first.
	if d := rv.Focus[0].Diff; d == nil || len(d.Hunks) == 0 || !d.Hunks[0].First || d.Hunks[0].Within == nil ||
		len(d.Hunks[0].Lines) == 0 || d.Shown == 0 || rv.Reading.Shown < d.Shown || rv.Reading.Changed < rv.Reading.Shown {
		t.Errorf("diff = %+v, reading %+v", d, rv.Reading)
	}
	b := rv.Blast
	if len(b.Callers) != 1 || b.Callers[0].Name != "app.Run" || !b.Callers[0].Outside || b.CallSites != 2 {
		t.Errorf("blast = %+v", b)
	}
	if !slices.Equal(b.APIChanges, []string{"store.Open"}) {
		t.Errorf("API changes = %q", b.APIChanges)
	}
	rel := rv.Relations
	if rel.AddedDeps == nil || rel.AddedRefs == nil || rel.NewPackages == nil || len(rel.AddedDeps)+len(rel.AddedRefs) > 0 {
		t.Errorf("relations = %+v, want empty lists", rel)
	}

	if code := get(t, ts, "/api/review?head=nope", nil); code != http.StatusBadRequest {
		t.Errorf("unknown head: status %d, want 400", code)
	}

	// Without capslock, asking for a trace still reviews, untraced.
	rv = reviewJSON{}
	if code := get(t, ts, "/api/review?path=util&caps=1", &rv); code != http.StatusOK || rv.Traceable || rv.Traced || len(rv.Changes) != 1 {
		t.Errorf("caps=1 without capslock: status %d, traceable %v, traced %v, %d changes", code, rv.Traceable, rv.Traced, len(rv.Changes))
	}
}

func TestFocusJSON(t *testing.T) {
	fs := focusesJSON([]review.Focus{{
		Kind: review.FocusExternal, Name: "payments.Authorize", Change: 0,
		Capabilities: []review.Capability{{Name: "MODIFY_SYSTEM_STATE/ENV", New: true, Elided: 2, Path: []review.Step{
			{Package: "example.com/shop/payments", Name: "payments.Authorize"},
			{Package: "os", Name: "os.Setenv", Path: "payments/payments.go", Line: 7},
			{Package: "syscall", Name: "syscall.Setenv"},
		}}},
	}, {Kind: review.FocusBehavior, Name: "billing.Total", Change: 1}})
	if fs[0].Kind != "external" || len(fs[0].Capabilities) != 1 || fs[1].Capabilities != nil {
		t.Fatalf("focus = %+v", fs)
	}
	c := fs[0].Capabilities[0]
	if c.Label != "env" || !c.New || c.Elided != 2 || c.Leaves != 1 || c.LeavesChange != 1 || len(c.Path) != 3 || c.Path[1].Name != "os.Setenv" || c.Path[1].Line != 7 {
		t.Errorf("capability = %+v", c)
	}
	if e := fs[0].Exit; e == nil || e.Name != "os.Setenv" || e.Path != "payments/payments.go" || e.Line != 7 {
		t.Errorf("exit = %+v, want os.Setenv at payments/payments.go:7", e)
	}
	if fs[1].Exit != nil {
		t.Errorf("an edit's exit = %+v", fs[1].Exit)
	}
	if fs[0].Through != nil || c.ThroughAt != -1 {
		t.Errorf("an item alone meets at %+v, step %d", fs[0].Through, c.ThroughAt)
	}

	// Listed with others, an item says where their paths meet, and where
	// its own path passes there.
	grouped := review.Focus{
		Kind: review.FocusExternal, Name: "billing.Charge", Change: 2,
		Through: review.Step{Package: "example.com/shop/payments", Name: "payments.Authorize"},
		Capabilities: []review.Capability{{Name: "NETWORK", Path: []review.Step{
			{Package: "example.com/shop/billing", Name: "billing.Charge"},
			{Package: "example.com/shop/payments", Name: "payments.Authorize", Path: "billing/billing.go", Line: 6},
			{Package: "net/http", Name: "http.Get", Path: "payments/payments.go", Line: 6},
		}}},
	}
	g := focusesJSON([]review.Focus{grouped})[0]
	if g.Diff != nil {
		t.Errorf("an item without a diff has %+v", g.Diff)
	}
	if g.Through == nil || g.Through.Name != "payments.Authorize" || g.Through.Path != "" || g.Capabilities[0].ThroughAt != 1 {
		t.Errorf("grouped: through %+v, at step %d", g.Through, g.Capabilities[0].ThroughAt)
	}
}

func TestReviewOptions(t *testing.T) {
	hs := newHistory(t)
	_, ts := hs.server(t, false)
	var opts reviewOptionsJSON
	get(t, ts, "/api/review/options", &opts)
	if opts.Head != "feature/min" || opts.Target != "master" {
		t.Errorf("head %q, target %q", opts.Head, opts.Target)
	}
	if want := []string{"feature/min", "master"}; !slices.Equal(opts.Branches, want) {
		t.Errorf("branches = %q, want %q", opts.Branches, want)
	}
	if want := []string{"app", "store", "util"}; !slices.Equal(opts.Dirs, want) {
		t.Errorf("dirs = %q, want %q", opts.Dirs, want)
	}

	opts = reviewOptionsJSON{}
	get(t, ts, "/api/review/options?head="+hs.first, &opts)
	if want := []string{"app", "store", "util"}; !slices.Equal(opts.Dirs, want) {
		t.Errorf("dirs at the first commit = %q, want %q", opts.Dirs, want)
	}
}

func TestReviewPage(t *testing.T) {
	hs := newHistory(t)
	_, ts := hs.server(t, false)
	resp, err := http.Get(ts.URL + "/review")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `<script src="review.js">`) {
		t.Errorf("GET /review: %d\n%.300s", resp.StatusCode, body)
	}
}

// Once the history is indexed, an edit of existing code carries what the
// history says of the symbol before the change.
func TestReviewAPIHistory(t *testing.T) {
	hs := newHistory(t)
	_, ts := hs.server(t, true)
	var rv reviewJSON
	if code := get(t, ts, "/api/review?head="+hs.sig+"&base="+hs.first, &rv); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if len(rv.Focus) == 0 || rv.Focus[0].Name != "store.Open" {
		t.Fatalf("focus = %+v", rv.Focus)
	}
	// Its author wrote it, and nothing edited it since: nothing to say.
	h := rv.Focus[0].History
	if h == nil || h.Edits != 0 || !h.Known || h.FirstEdit || h.Familiarity != 1 || h.Factor != 1 || h.Notes == nil || len(h.Notes) != 0 {
		t.Errorf("history of store.Open = %+v", h)
	}
	if rv.HistoryNote != "" {
		t.Errorf("history note = %q, want none", rv.HistoryNote)
	}
	if h != nil && (h.Missing == nil || len(h.Missing) != 0) {
		t.Errorf("missing = %+v, want an empty list", h.Missing)
	}
	// No test calls store.Open, and the merge request changes none.
	if ev := rv.Focus[0].Evidence; ev == nil || ev.Calling != 0 || ev.Nearby || ev.Factor <= 1 || ev.Note != "no test calls it, and no test of its package changed" {
		t.Errorf("evidence of store.Open = %+v", ev)
	}
}

// An author who wrote none of the indexed commits before the merge request
// edits everything for the first time: the review says so once, under
// historyNote, and the item neither says it nor moves by it.
func TestReviewAPIHistoryUnknownAuthor(t *testing.T) {
	hs := newHistory(t)
	hs.repo.git("config", "user.name", "Bob")
	hs.repo.git("config", "user.email", "bob@example.com")
	head := hs.repo.commit("Open read-only by default", map[string]string{
		"store/store.go": strings.Replace(storeV2, "if readOnly {", "if !readOnly {", 1),
	})
	_, ts := hs.server(t, true)
	var rv struct {
		HistoryNote string      `json:"historyNote"`
		Focus       []focusJSON `json:"focus"`
	}
	if code := get(t, ts, "/api/review?head="+head+"&base="+hs.last, &rv); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	note, focus := rv.HistoryNote, rv.Focus
	if !strings.HasPrefix(note, "the merge request's author wrote none of the indexed commits before it, which follow first parents") {
		t.Errorf("historyNote = %q", note)
	}
	if len(focus) == 0 || focus[0].Name != "store.Open" {
		t.Fatalf("focus = %+v", focus)
	}
	h := focus[0].History
	if h == nil || !h.Known || !h.FirstEdit || h.Factor != 1 || h.Notes == nil || len(h.Notes) != 0 {
		t.Errorf("history of store.Open = %+v", h)
	}
}
