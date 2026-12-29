package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"huginn/internal/gittest"
	"huginn/internal/review"
	"huginn/internal/semdiff"
)

// shop makes a repository whose branch feature, checked out, makes billing
// use a new package payments and web call billing.
func shop(t *testing.T) *gittest.Repo {
	t.Helper()
	// Run as on a laptop, whatever CI runs the tests.
	for _, v := range []string{"CI_MERGE_REQUEST_DIFF_BASE_SHA", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "GITHUB_BASE_REF"} {
		t.Setenv(v, "")
	}
	r := gittest.New(t)
	r.Commit("root", map[string]string{
		"go.mod":             "module example.com/shop\n",
		"billing/billing.go": "package billing\n\nfunc Charge(n int) int { return n }\n",
		"web/web.go":         "package web\n\nfunc Serve() {}\n",
	})
	r.Git("checkout", "-q", "-b", "feature")
	r.Commit("pay", map[string]string{
		"payments/payments.go": "package payments\n\nfunc Authorize(n int) bool { return n > 0 }\n",
		"billing/billing.go":   "package billing\n\nimport \"example.com/shop/payments\"\n\nfunc Charge(n int) int {\n\tif !payments.Authorize(n) {\n\t\treturn 0\n\t}\n\treturn n\n}\n",
		"web/web.go":           "package web\n\nimport \"example.com/shop/billing\"\n\nfunc Serve() { billing.Charge(1) }\n",
	})
	return r
}

// runReview reviews as huginn review does with args, without capslock: the
// shop's code reaches nothing outside the process, and tracing it takes
// seconds. TestReviewCapabilities prints what capslock finds.
func runReview(t *testing.T, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := reviewMergeRequest(context.Background(), &out, &errOut, append([]string{"-caps=false"}, args...)); err != nil {
		t.Fatalf("review %q: %v\n%s", args, err, errOut.String())
	}
	return out.String()
}

func TestReview(t *testing.T) {
	r := shop(t)
	out := runReview(t, "-C", r.Dir, "billing")
	for _, want := range []string{
		"review HEAD (",
		") into master\n",
		"· 1 commit\n",
		"scope: billing\n",
		"→ 1 semantic change across 1 symbol\n",
		"Look here first\n" +
			"  7 of the 9 lines it changes are shown here, those to read first\n" +
			"  [edit] billing.Charge  billing/billing.go:5\n" +
			"      1 new path: if !payments.Authorize(n) → return 0 · 1 way out changed\n" +
			"      +2 stmts · cyclomatic 1 → 2 · called by web.Serve\n",
		"    +2 stmts · cyclomatic 1 → 2\n" +
			"    paths: 1 new path: if !payments.Authorize(n) → return 0 · 1 way out changed\n" +
			"      + if !payments.Authorize(n) → return 0\n" +
			"        return n\n" +
			"    ways out\n" +
			"      + return 0  ⇐ !payments.Authorize(n)\n" +
			"        return n\n",
		"  [import] example.com/shop/billing → example.com/shop/payments  billing/billing.go:6\n" +
			"      new import · 1 reference · out of the scope\n",
		"Impact\n  1 call site in 1 declaration, 1 package\n  outside the scope: 1 call site in 1 declaration, 1 package\n    example.com/shop/web\n",
		"  web.Serve  web/web.go:5  ×1 (outside)\n",
		"  + example.com/shop/billing → example.com/shop/payments  (out of the scope)\n" +
			"      billing.Charge → payments.Authorize  billing/billing.go:6  ×1\n",
		"  + example.com/shop/web → example.com/shop/billing  (into the scope)\n" +
			"      web.Serve → billing.Charge  web/web.go:5  ×1\n",
		"[body edit] func billing.Charge",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// payments is outside the scope; the reader is told only how billing
	// reaches it.
	if strings.Contains(out, "new package") || strings.Contains(out, "payments.go") {
		t.Errorf("output reports outside the scope:\n%s", out)
	}
}

func TestReviewFormats(t *testing.T) {
	r := shop(t)
	md := runReview(t, "-C", r.Dir, "-format", "markdown", "billing")
	for _, want := range []string{
		"### huginn review of `billing`\n",
		"#### Look here first\n\n7 of the 9 lines it changes are shown here, those to read first.\n\n- **edit** `billing.Charge` at `billing/billing.go:5`: 1 new path: if !payments.Authorize(n) → return 0 · 1 way out changed — +2 stmts · cyclomatic 1 → 2 · called by `web.Serve`\n",
		"  \n  Paths: 1 new path: if !payments.Authorize(n) → return 0 · 1 way out changed\n" +
			"  ```diff\n  + if !payments.Authorize(n) → return 0\n    return n\n  ```\n",
		"**Outside the scope: 1 call site in 1 declaration, 1 package** (`example.com/shop/web`).",
		"| `web.Serve` | `web/web.go:5` | ×1 **outside** |",
		"- **+** `example.com/shop/billing` → `example.com/shop/payments` (new import, **out of the scope**)\n",
		"<details><summary>Changes (1 symbol)</summary>",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}

	var rv struct {
		Target  string
		Commits []string
		Scope   []string
		Paths   []struct {
			Change int
			Kind   string
			Steps  []struct{ Mark, Kind, Text, Then string }
		}
		Report struct {
			Counts    map[string]int
			Relations struct {
				AddedDeps []struct{ From, To, Crossing string }
			}
		}
	}
	if err := json.Unmarshal([]byte(runReview(t, "-C", r.Dir, "-format", "json", "billing")), &rv); err != nil {
		t.Fatal(err)
	}
	if rv.Target != "master" || len(rv.Commits) != 1 || !slices.Equal(rv.Scope, []string{"billing"}) {
		t.Errorf("json: target %q, %d commits, scope %q", rv.Target, len(rv.Commits), rv.Scope)
	}
	if p := rv.Paths; len(p) != 1 || p[0].Kind != "changed" || len(p[0].Steps) != 2 ||
		p[0].Steps[0].Mark != "added" || p[0].Steps[0].Kind != "decision" || p[0].Steps[0].Then != "return 0" {
		t.Errorf("json paths = %+v", p)
	}
	if rv.Report.Counts["body edit"] != 1 {
		t.Errorf("json counts = %v", rv.Report.Counts)
	}
	if d := rv.Report.Relations.AddedDeps; len(d) != 2 || d[0].Crossing != "outward" || d[1].Crossing != "inward" {
		t.Errorf("json deps = %+v", d)
	}
}

// TestReviewCapabilities prints a change reaching the network, as capslock
// traced it, and a traced change reaching nothing outside the process.
func TestReviewCapabilities(t *testing.T) {
	rv := &review.Review{
		Report: &semdiff.Report{Changes: []semdiff.Change{{Name: "payments.Authorize", Symbol: "func"}}},
		Traced: true,
		Focus: []review.Focus{{
			Kind: review.FocusExternal, Name: "payments.Authorize", Path: "payments/payments.go", Line: 5, What: "+1 stmt", Change: 0,
			Reaches: []semdiff.Caller{{Name: "billing.Charge", Calls: 1}},
			Capabilities: []review.Capability{
				{Name: "NETWORK", New: true, Elided: 1, Path: []review.Step{
					{Name: "payments.Authorize"},
					{Name: "http.Get", Path: "payments/payments.go", Line: 6},
					{Name: "net.(*Dialer).DialContext"},
				}},
				{Name: "MODIFY_SYSTEM_STATE/ENV", Path: []review.Step{
					{Name: "payments.Authorize.func1"},
					{Name: "payments.setProxy", Path: "payments/payments.go", Line: 9},
					{Name: "os.Setenv", Path: "payments/proxy.go", Line: 4},
				}},
			},
		}},
	}
	var text, md bytes.Buffer
	(&printer{w: &text}).focus(rv)
	want := "  [external] payments.Authorize  payments/payments.go:5\n" +
		"      +1 stmt · called by billing.Charge\n" +
		"      network (new): http.Get → … → net.(*Dialer).DialContext  payments/payments.go:6\n" +
		"      env: payments.Authorize.func1 → payments.setProxy → os.Setenv  payments/proxy.go:4\n"
	if !strings.Contains(text.String(), want) || strings.Contains(text.String(), "traced with capslock") {
		t.Errorf("text:\n%s\nwant\n%s", text.String(), want)
	}
	(&markdown{w: &md}).focus(rv)
	wantMD := "- **external** `payments.Authorize` at `payments/payments.go:5`: +1 stmt · called by `billing.Charge`\n" +
		"  - network (new): `http.Get` → … → `net.(*Dialer).DialContext` at `payments/payments.go:6`\n"
	if !strings.Contains(md.String(), wantMD) {
		t.Errorf("markdown:\n%s\nwant\n%s", md.String(), wantMD)
	}

	rv.Focus = nil
	text.Reset()
	(&printer{w: &text}).focus(rv)
	if !strings.Contains(text.String(), "  "+noneOutside+"\n") {
		t.Errorf("text without anything outside:\n%s", text.String())
	}
}

// TestReviewCapabilitiesGrouped lists the changes reaching outside the
// process together when they leave the changed code by the same call,
// Authorize's call to an unchanged client that goes on to the network:
// from that call, or from where their paths meet when the review found it,
// their own paths stopping there; and the change leaving elsewhere on its
// own.
func TestReviewCapabilitiesGrouped(t *testing.T) {
	network := func(lastChanged int, steps ...review.Step) review.Capability {
		return review.Capability{Name: "NETWORK", New: true, Elided: 1, LastChanged: lastChanged, Path: append(steps,
			review.Step{Name: "client.Do", Path: "payments/payments.go", Line: 6},
			review.Step{Name: "http.Get", Path: "client/client.go", Line: 9},
			review.Step{Name: "net.(*Dialer).DialContext"})}
	}
	rv := &review.Review{
		Report: &semdiff.Report{Changes: []semdiff.Change{
			{Name: "payments.Authorize", Symbol: "func"}, {Name: "billing.Charge", Symbol: "func"}, {Name: "store.Load", Symbol: "func"},
		}},
		Traced: true,
		Focus: []review.Focus{{
			Kind: review.FocusExternal, Name: "payments.Authorize", Path: "payments/payments.go", Line: 5, What: "+1 stmt", Change: 0,
			Reaches:      []semdiff.Caller{{Name: "billing.Charge", Calls: 1}},
			Capabilities: []review.Capability{network(0, review.Step{Name: "payments.Authorize"})},
		}, {
			Kind: review.FocusExternal, Name: "billing.Charge", Path: "billing/billing.go", Line: 5, What: "+2 stmts", Change: 1,
			Capabilities: []review.Capability{
				network(1, review.Step{Name: "billing.Charge"}, review.Step{Name: "payments.Authorize", Path: "billing/billing.go", Line: 6}),
				{Name: "FILES", Path: []review.Step{{Name: "billing.Charge"}, {Name: "os.ReadFile", Path: "billing/billing.go", Line: 8}}},
			},
		}, {
			Kind: review.FocusExternal, Name: "store.Load", Path: "store/store.go", Line: 4, What: "body edited, same size", Change: 2,
			Capabilities: []review.Capability{{Name: "FILES", Path: []review.Step{{Name: "store.Load"}, {Name: "os.ReadFile", Path: "store/store.go", Line: 5}}}},
		}},
	}
	var text, md bytes.Buffer
	(&printer{w: &text}).focus(rv)
	want := "  [external] client.Do → http.Get → … → net.(*Dialer).DialContext  payments/payments.go:6\n" +
		"      2 changes reach outside through this call, leaving the repository's code at client/client.go:9\n" +
		"      payments.Authorize  payments/payments.go:5\n" +
		"          +1 stmt · called by billing.Charge\n" +
		"          network (new): client.Do\n" +
		"      billing.Charge  billing/billing.go:5\n" +
		"          +2 stmts · nothing calls it\n" +
		"          network (new): payments.Authorize → client.Do\n" +
		"          files: os.ReadFile  billing/billing.go:8\n" +
		"  [external] store.Load  store/store.go:4\n" +
		"      body edited, same size · nothing calls it\n" +
		"      files: os.ReadFile  store/store.go:5\n"
	if !strings.Contains(text.String(), want) {
		t.Errorf("text:\n%s\nwant\n%s", text.String(), want)
	}
	(&markdown{w: &md}).focus(rv)
	wantMD := "- **external** `client.Do` → `http.Get` → … → `net.(*Dialer).DialContext` at `payments/payments.go:6`: " +
		"2 changes reach outside through this call, leaving the repository's code at `client/client.go:9`\n" +
		"  - `payments.Authorize` at `payments/payments.go:5`: +1 stmt · called by `billing.Charge`\n" +
		"    - network (new): `client.Do`\n" +
		"  - `billing.Charge` at `billing/billing.go:5`: +2 stmts · nothing calls it\n" +
		"    - network (new): `payments.Authorize` → `client.Do`\n" +
		"    - files: `os.ReadFile` at `billing/billing.go:8`\n" +
		"- **external** `store.Load` at `store/store.go:4`: body edited, same size · nothing calls it\n"
	if !strings.Contains(md.String(), wantMD) {
		t.Errorf("markdown:\n%s\nwant\n%s", md.String(), wantMD)
	}

	// Where their paths meet, at Authorize, which Charge calls, the group
	// starts there, and each path stops there: Authorize's is all above.
	for i := range 2 {
		rv.Focus[i].Through = review.Step{Name: "payments.Authorize"}
	}
	text.Reset()
	(&printer{w: &text}).focus(rv)
	want = "  [external] payments.Authorize → client.Do → http.Get → … → net.(*Dialer).DialContext  payments/payments.go:5\n" +
		"      2 changes reach outside through it, leaving the changed code at payments/payments.go:6 and the repository's at client/client.go:9\n" +
		"      payments.Authorize  payments/payments.go:5\n" +
		"          +1 stmt · called by billing.Charge\n" +
		"          network (new)\n" +
		"      billing.Charge  billing/billing.go:5\n" +
		"          +2 stmts · nothing calls it\n" +
		"          network (new): payments.Authorize\n" +
		"          files: os.ReadFile  billing/billing.go:8\n"
	if !strings.Contains(text.String(), want) {
		t.Errorf("text where the paths meet:\n%s\nwant\n%s", text.String(), want)
	}
	md.Reset()
	(&markdown{w: &md}).focus(rv)
	wantMD = "- **external** `payments.Authorize` → `client.Do` → `http.Get` → … → `net.(*Dialer).DialContext` at `payments/payments.go:5`: " +
		"2 changes reach outside through it, leaving the changed code at `payments/payments.go:6` and the repository's at `client/client.go:9`\n" +
		"  - `payments.Authorize` at `payments/payments.go:5`: +1 stmt · called by `billing.Charge`\n" +
		"    - network (new)\n" +
		"  - `billing.Charge` at `billing/billing.go:5`: +2 stmts · nothing calls it\n" +
		"    - network (new): `payments.Authorize`\n"
	if !strings.Contains(md.String(), wantMD) {
		t.Errorf("markdown where the paths meet:\n%s\nwant\n%s", md.String(), wantMD)
	}

	// Past review.FocusShown items, a group shows those that fit and keeps all of
	// them for its header, and the rest are counted.
	authorize := rv.Focus[0]
	rv.Focus = nil
	for range review.FocusShown + 2 {
		rv.Focus = append(rv.Focus, authorize)
	}
	shown, moreOutside, _ := shownFocus(rv.Focus)
	if len(shown) != 1 {
		t.Fatalf("shown %d runs, want 1", len(shown))
	}
	if len(shown[0].items) != review.FocusShown || len(shown[0].all) != review.FocusShown+2 || moreOutside != 2 {
		t.Errorf("shown %d runs, the first %d items of %d, %d more", len(shown), len(shown[0].items), len(shown[0].all), moreOutside)
	}
}

func TestReviewWholeRepository(t *testing.T) {
	r := shop(t)
	out := runReview(t, "-C", r.Dir)
	for _, want := range []string{"new package example.com/shop/payments\n", "→ 3 semantic changes across 3 symbols\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "scope") {
		t.Errorf("unscoped review mentions a scope:\n%s", out)
	}
}

// The impact counts production code first and the tests apart, and lists
// the production callers before the tests, though the test calls more.
func TestReviewImpactCountsTestsApart(t *testing.T) {
	r := shop(t)
	r.Commit("test", map[string]string{
		"billing/billing_test.go": "package billing\n\nimport \"testing\"\n\nfunc TestCharge(t *testing.T) { Charge(1); Charge(2); Charge(3) }\n",
	})
	out := runReview(t, "-C", r.Dir, "billing")
	for _, want := range []string{
		"Impact\n  1 call site in 1 declaration, 1 package · 3 more in tests\n",
		"  web.Serve  web/web.go:5  ×1 (outside)\n  billing.TestCharge  billing/billing_test.go:5  ×3 (test)\n",
		"      +2 stmts · cyclomatic 1 → 2 · called by web.Serve · 1 in tests\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	md := runReview(t, "-C", r.Dir, "-format", "markdown", "billing")
	if want := "1 call site in 1 declaration, 1 package. 3 more in tests."; !strings.Contains(md, want) {
		t.Errorf("markdown lacks %q:\n%s", want, md)
	}
}

func TestOpenScoped(t *testing.T) {
	r := shop(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name, dir string
		folders   []string
		want      []string
	}{
		{"relative to -C", r.Dir, []string{"billing", "web/web.go"}, []string{"billing", "web/web.go"}},
		{"a folder alone finds its repository", "", []string{filepath.Join(r.Dir, "billing")}, []string{"billing"}},
		{"a folder the merge request removes", "", []string{filepath.Join(r.Dir, "gone", "deep")}, []string{"gone/deep"}},
		{"the root is everything", r.Dir, []string{"billing", "."}, nil},
		{"no folders", r.Dir, nil, nil},
	} {
		_, scope, err := openScoped(ctx, tc.dir, tc.folders)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !slices.Equal(scope, tc.want) {
			t.Errorf("%s: scope %q, want %q", tc.name, scope, tc.want)
		}
	}
	if _, _, err := openScoped(ctx, r.Dir, []string{".."}); err == nil || !strings.Contains(err.Error(), "not in the repository") {
		t.Errorf("folder above the repository: err = %v", err)
	}
}

// With -history, an edit of a symbol that was fixed before says so in
// every format, and without it the review says nothing of the history. Its
// author wrote none of the commits before it, which the review says once
// in every format, and the item does not.
func TestReviewHistory(t *testing.T) {
	charge := func(n int) string {
		return "package billing\n\nfunc Charge(n int) int {\n" + strings.Repeat("\tn++\n", n) + "\treturn n\n}\n"
	}
	r := gittest.New(t)
	for _, v := range []string{"CI_MERGE_REQUEST_DIFF_BASE_SHA", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "GITHUB_BASE_REF"} {
		t.Setenv(v, "")
	}
	r.Commit("Add billing", map[string]string{"go.mod": "module example.com/shop\n", "billing/billing.go": charge(1)})
	r.Commit("Fix rounding", map[string]string{"billing/billing.go": charge(2)})
	r.Commit("Fix negative amounts", map[string]string{"billing/billing.go": charge(3)})
	r.Git("checkout", "-q", "-b", "feature")
	r.Git("config", "user.name", "Bob")
	r.Commit("Charge in cents", map[string]string{"billing/billing.go": charge(5)})

	const tests = "tests: no test calls it, and no test of its package changed"
	const note = "history: 2 of its 2 edits were fixes"
	const once = "history: the merge request's author wrote none of the indexed commits before it, which follow first parents: " +
		"every edit is a first edit, so that is not noted on each item and ranks none"
	if out := runReview(t, "-C", r.Dir); strings.Contains(out, "history") {
		t.Errorf("review without -history mentions it:\n%s", out)
	}
	if out := runReview(t, "-C", r.Dir, "-history"); !strings.Contains(out, "      +2 stmts · nothing calls it\n      "+tests+"\n      "+note+"\n") ||
		!strings.Contains(out, "\nLook here first\n  2 of the 2 lines it changes are shown here, those to read first\n  "+once+"\n  [edit] ") || strings.Contains(out, "first edit here") {
		t.Errorf("text lacks the history lines, or says first edit on the item:\n%s", out)
	}
	if out := runReview(t, "-C", r.Dir, "-history", "-format", "markdown"); !strings.Contains(out, "\n  - "+tests+"\n  - "+note+"\n") ||
		!strings.Contains(out, "#### Look here first\n\n2 of the 2 lines it changes are shown here, those to read first.\n\n"+once+"\n\n- **edit** ") || strings.Contains(out, "first edit here") {
		t.Errorf("markdown lacks the history lines, or says first edit on the item:\n%s", out)
	}
	var rv struct {
		HistoryNote string
		Focus       []struct{ History *review.SymbolHistory }
	}
	if err := json.Unmarshal([]byte(runReview(t, "-C", r.Dir, "-history", "-format", "json")), &rv); err != nil {
		t.Fatal(err)
	}
	if len(rv.Focus) != 1 || rv.Focus[0].History == nil || rv.Focus[0].History.Fixes != 2 || rv.Focus[0].History.Factor != 1.5 ||
		!rv.Focus[0].History.FirstEdit || len(rv.Focus[0].History.Notes) != 1 {
		t.Errorf("JSON focus = %+v", rv.Focus[0].History)
	}
	if "history: "+rv.HistoryNote != once {
		t.Errorf("JSON history note = %q", rv.HistoryNote)
	}
	if out := runReview(t, "-C", r.Dir, "-format", "json"); strings.Contains(out, `"History`) {
		t.Errorf("JSON without -history has a History field")
	}
}

// Each item of the focus comes with the lines to read first, in every
// format, within the budget -diff sets.
func TestReviewDiff(t *testing.T) {
	r := shop(t)
	const text = "" +
		"        - func Charge(n int) int { return n }\n" +
		"      5 + func Charge(n int) int {\n" +
		"      6 +     if !payments.Authorize(n) {\n" +
		"      7 +         return 0\n" +
		"      8 +     }\n" +
		"      9 +     return n\n" +
		"     10 + }\n"
	if out := runReview(t, "-C", r.Dir); !strings.Contains(out, text) || !strings.Contains(out, "\n  9 of the 16 lines it changes are shown here, those to read first\n") {
		t.Errorf("text lacks the diff:\n%s", out)
	}
	if out := runReview(t, "-C", r.Dir, "-diff", "7"); !strings.Contains(out, text) || !strings.Contains(out, "       … 2 changed lines not shown\n") {
		t.Errorf("text with 7 lines lacks the first diff, or shows the second:\n%s", out)
	}
	if out := runReview(t, "-C", r.Dir, "-diff", "0"); strings.Contains(out, "+ func Charge") || strings.Contains(out, "shown") {
		t.Errorf("text with -diff 0 shows or counts lines:\n%s", out)
	}
	const md = "\n  ```diff\n  @@ line 5 @@\n" +
		"  -func Charge(n int) int { return n }\n" +
		"  +func Charge(n int) int {\n" +
		"  +\tif !payments.Authorize(n) {\n" +
		"  +\t\treturn 0\n" +
		"  +\t}\n" +
		"  +\treturn n\n" +
		"  +}\n  ```\n"
	if out := runReview(t, "-C", r.Dir, "-format", "markdown"); !strings.Contains(out, md) {
		t.Errorf("markdown lacks the diff:\n%s", out)
	}
	var rv struct {
		Reading review.Reading
		Focus   []struct{ Diff *review.Diff }
	}
	if err := json.Unmarshal([]byte(runReview(t, "-C", r.Dir, "-format", "json")), &rv); err != nil {
		t.Fatal(err)
	}
	if rv.Reading != (review.Reading{Shown: 9, Changed: 16}) || len(rv.Focus) == 0 || rv.Focus[0].Diff == nil ||
		len(rv.Focus[0].Diff.Hunks) != 1 || !rv.Focus[0].Diff.Hunks[0].First || len(rv.Focus[0].Diff.Hunks[0].Lines) != 7 {
		t.Errorf("JSON reading %+v, focus %+v", rv.Reading, rv.Focus)
	}
}

// A hunk says what encloses it, and one of moved lines where they went. A
// fence in the code does not end the fenced block.
func TestDiffText(t *testing.T) {
	d := &review.Diff{Changed: 3, Shown: 1, Hunks: []review.DiffHunk{
		{Lines: []review.DiffLine{{Op: review.LineAdded, New: 2, Text: "left out"}}},
		{
			First: true, Within: []string{"func F(" + strings.Repeat("x", 90), "if ok"},
			Lines: []review.DiffLine{
				{Op: review.LineMoved, Old: 7, Text: "… 9 lines now in g"},
				{Op: review.LineAdded, New: 5, Text: "\ts := \"```\""},
				{Op: review.LineSame, Old: 16, New: 6},
			},
		},
	}}
	within := "func F(" + strings.Repeat("x", withinWidth-8) + "… › if ok"
	var text, md bytes.Buffer
	(&printer{w: &text}).diff(d, "")
	if want := "     @ " + within + "\n      > … 9 lines now in g\n    5 +     s := \"```\"\n    6\n     … 2 more changed lines not shown\n"; text.String() != want {
		t.Errorf("text:\n%s\nwant:\n%s", text.String(), want)
	}
	(&markdown{w: &md}).diff(d, "  ")
	if want := "\n  ```diff\n  @@ line 5 @@ " + within + "\n  !… 9 lines now in g\n  +\ts := \"'''\"\n   \n  ```\n\n  2 more changed lines not shown.\n\n"; md.String() != want {
		t.Errorf("markdown:\n%s\nwant:\n%s", md.String(), want)
	}
}
