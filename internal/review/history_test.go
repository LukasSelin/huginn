package review

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"huginn/internal/git"
	"huginn/internal/gittest"
	"huginn/internal/lineage"
)

// billingSrc is a package whose Charge and Refund have the given number of
// statements before their return.
func billingSrc(charge, refund int) string {
	body := func(n int) string { return strings.Repeat("\tn++\n", n) }
	return fmt.Sprintf("package billing\n\nfunc Charge(n int) int {\n%s\treturn n\n}\n\nfunc Refund(n int) int {\n%s\treturn n\n}\n",
		body(charge), body(refund))
}

const webSrc = "package web\n\nimport \"example.com/shop/billing\"\n\nfunc Serve() { billing.Charge(1); billing.Refund(2) }\n"

// historyRepo is a shop whose Charge Ada edited three times, twice to fix
// it, and whose Refund she never touched again; on the branch feature, Bob
// then edits both, Refund the most, and fixes his own edit of Refund.
func historyRepo(t *testing.T) *gittest.Repo {
	r := gittest.New(t)
	r.Commit("Add billing", map[string]string{
		"go.mod":             "module example.com/shop\n",
		"billing/billing.go": billingSrc(1, 1),
		"web/web.go":         webSrc,
	})
	r.Commit("Add tax to Charge", map[string]string{"billing/billing.go": billingSrc(2, 1)})
	r.Commit("Fix rounding in Charge", map[string]string{"billing/billing.go": billingSrc(3, 1)})
	r.Commit("fix: negative amounts", map[string]string{"billing/billing.go": billingSrc(4, 1)})
	return r
}

func asBob(r *gittest.Repo) {
	r.Git("checkout", "-q", "-b", "feature")
	r.Git("config", "user.name", "Bob")
	r.Git("config", "user.email", "bob@example.com")
	r.Commit("Charge and refund in cents", map[string]string{"billing/billing.go": billingSrc(9, 6)})
	r.Commit("Fix Refund", map[string]string{"billing/billing.go": billingSrc(9, 7)})
}

func reviewWith(t *testing.T, r *gittest.Repo, indexed string) *Review {
	t.Helper()
	ctx := context.Background()
	repo, err := git.Open(ctx, r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Base: "master", Head: "feature"}
	if indexed != "" {
		if opts.History, err = lineage.Build(ctx, repo, lineage.BuildOptions{Options: git.Options{Branch: indexed}}); err != nil {
			t.Fatal(err)
		}
	}
	rv, err := Build(ctx, repo, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rv
}

func focusNames(rv *Review) []string {
	var names []string
	for _, f := range rv.Focus {
		names = append(names, f.Name)
	}
	return names
}

func TestFocusHistory(t *testing.T) {
	r := historyRepo(t)
	asBob(r)

	// Without a history, the larger edit comes first and nothing is said.
	rv := reviewWith(t, r, "")
	if got := focusNames(rv); !slices.Equal(got, []string{"billing.Refund", "billing.Charge"}) {
		t.Fatalf("focus without history = %q", got)
	}
	for _, f := range rv.Focus {
		if f.History != nil {
			t.Errorf("%s has a history without an index: %+v", f.Name, f.History)
		}
	}
	if js, err := json.Marshal(rv.Focus); err != nil || bytes.Contains(js, []byte("History")) {
		t.Errorf("JSON without history mentions it: %s (%v)", js, err)
	}

	// The history lifts Charge, fixed twice in three edits, over Refund,
	// whether it ends at the merge base or holds the merge request too:
	// Bob's own fix and edits count for nothing.
	for _, indexed := range []string{"master", "feature"} {
		rv := reviewWith(t, r, indexed)
		if got := focusNames(rv); !slices.Equal(got, []string{"billing.Charge", "billing.Refund"}) {
			t.Fatalf("indexed %s: focus = %q", indexed, got)
		}
		charge, refund := rv.Focus[0].History, rv.Focus[1].History
		if charge == nil || refund == nil {
			t.Fatalf("indexed %s: histories %+v, %+v", indexed, charge, refund)
		}
		if charge.Edits != 3 || charge.Fixes != 2 || !charge.Known || !charge.FirstEdit || charge.Familiarity != 0 || charge.Departed != 0 ||
			!slices.Equal(charge.Notes, []string{"2 of its 3 edits were fixes", "first edit here by its author"}) {
			t.Errorf("indexed %s: Charge = %+v", indexed, charge)
		}
		if want := 1 + fixTerm*2/3 + firstEditTerm; charge.Factor != want {
			t.Errorf("indexed %s: Charge factor = %v, want %v", indexed, charge.Factor, want)
		}
		if refund.Edits != 0 || refund.Fixes != 0 || !refund.FirstEdit || refund.Factor != 1+firstEditTerm ||
			!slices.Equal(refund.Notes, []string{"first edit here by its author"}) {
			t.Errorf("indexed %s: Refund = %+v", indexed, refund)
		}
	}
}

// An author editing their own code is familiar with it, and one fix does
// not make a symbol fix-prone: the history says nothing and moves nothing.
func TestFocusHistoryFamiliar(t *testing.T) {
	r := gittest.New(t)
	r.Commit("Add billing", map[string]string{
		"go.mod":             "module example.com/shop\n",
		"billing/billing.go": billingSrc(1, 1),
		"web/web.go":         webSrc,
	})
	r.Commit("Fix Charge", map[string]string{"billing/billing.go": billingSrc(2, 1)})
	r.Git("checkout", "-q", "-b", "feature")
	r.Commit("Charge in cents", map[string]string{"billing/billing.go": billingSrc(5, 1)})

	rv := reviewWith(t, r, "master")
	if len(rv.Focus) != 1 || rv.Focus[0].History == nil {
		t.Fatalf("focus = %+v", rv.Focus)
	}
	h := rv.Focus[0].History
	if h.Edits != 1 || h.Fixes != 1 || !h.Known || h.FirstEdit || h.Familiarity != 1 || h.Factor != 1 || len(h.Notes) != 0 {
		t.Errorf("Charge = %+v, want a familiar author and nothing to say", h)
	}
	// Nothing to say is said as no notes, not as none known, in JSON as on
	// the review page.
	if js, err := json.Marshal(h); err != nil || !bytes.Contains(js, []byte(`"Notes":[]`)) {
		t.Errorf("JSON = %s (%v), want empty notes", js, err)
	}
}

// When the one who wrote a symbol has not committed for half a year, the
// history says those who know it have left.
func TestFocusHistoryDeparted(t *testing.T) {
	r := historyRepo(t)
	r.Days += 200
	asBob(r)
	for _, indexed := range []string{"master", "feature"} {
		rv := reviewWith(t, r, indexed)
		h := rv.Focus[0].History
		if rv.Focus[0].Name != "billing.Charge" || h == nil || h.Departed != 1 ||
			!slices.Equal(h.Notes, []string{"2 of its 3 edits were fixes", "first edit here by its author", "who knows it has left"}) {
			t.Errorf("indexed %s: %s = %+v", indexed, rv.Focus[0].Name, h)
		}
		if h != nil && h.Factor != maxFactor-fixTerm/3 {
			t.Errorf("indexed %s: factor = %v", indexed, h.Factor)
		}
	}
}

// Who still commits to the target has not left, though the history up to
// the merge base last saw them half a year before the merge request: what
// they did since on the target counts, whether the index ends at the merge
// base, at the target or at the head.
func TestFocusHistoryStaleBranch(t *testing.T) {
	r := historyRepo(t)
	base := r.Git("rev-parse", "HEAD")
	r.Git("branch", "feature")
	r.Days += 200
	r.Commit("Add a README", map[string]string{"README": "shop\n"})
	r.Days += 30
	r.Commit("Expand the README", map[string]string{"README": "the shop\n"})
	r.Days += 4
	r.Git("checkout", "-q", "feature")
	r.Git("config", "user.name", "Bob")
	r.Git("config", "user.email", "bob@example.com")
	r.Commit("Charge in cents", map[string]string{"billing/billing.go": billingSrc(9, 1)})

	for _, indexed := range []string{base, "master", "feature"} {
		rv := reviewWith(t, r, indexed)
		if len(rv.Focus) != 1 || rv.Focus[0].History == nil {
			t.Fatalf("indexed %.7s: focus = %+v", indexed, rv.Focus)
		}
		h := rv.Focus[0].History
		if h.Departed != 0 || !slices.Equal(h.Notes, []string{"2 of its 3 edits were fixes", "first edit here by its author"}) {
			t.Errorf("indexed %.7s: Charge = %+v", indexed, h)
		}
	}
}

// The target may move a symbol after the merge base: the history knows it
// by where it was then, whether the index holds the move or not.
func TestFocusHistoryMovedOnTarget(t *testing.T) {
	r := historyRepo(t)
	asBob(r)
	r.Git("checkout", "-q", "master")
	r.Git("config", "user.name", "Ada")
	r.Git("config", "user.email", "ada@example.com")
	r.Git("mv", "billing/billing.go", "billing/charge.go")
	r.Commit("Rename billing.go", nil)
	for _, indexed := range []string{"master", "feature"} {
		rv := reviewWith(t, r, indexed)
		if got := focusNames(rv); !slices.Equal(got, []string{"billing.Charge", "billing.Refund"}) {
			t.Fatalf("indexed %s: focus = %q", indexed, got)
		}
		charge, refund := rv.Focus[0].History, rv.Focus[1].History
		if charge == nil || refund == nil || charge.Edits != 3 || charge.Fixes != 2 || !refund.FirstEdit {
			t.Errorf("indexed %s: histories %+v, %+v", indexed, charge, refund)
		}
	}
}

// A symbol the merge request deletes keeps the history it had before,
// whether the index holds the deletion or not.
func TestFocusHistoryDeleted(t *testing.T) {
	r := historyRepo(t)
	r.Git("checkout", "-q", "-b", "feature")
	r.Git("config", "user.name", "Bob")
	r.Git("config", "user.email", "bob@example.com")
	r.Commit("Drop Charge", map[string]string{
		"billing/billing.go": "package billing\n\nfunc Refund(n int) int {\n\tn++\n\treturn n\n}\n",
		"web/web.go":         "package web\n\nimport \"example.com/shop/billing\"\n\nfunc Serve() { billing.Refund(2) }\n",
	})
	for _, indexed := range []string{"master", "feature"} {
		rv := reviewWith(t, r, indexed)
		var h *SymbolHistory
		for _, f := range rv.Focus {
			if f.Name == "billing.Charge" {
				h = f.History
			}
		}
		if h == nil || h.Edits != 3 || h.Fixes != 2 ||
			!slices.Equal(h.Notes, []string{"2 of its 3 edits were fixes", "first edit here by its author"}) {
			t.Errorf("indexed %s: Charge = %+v in %+v", indexed, h, rv.Focus)
		}
	}
}

// A history that holds nothing of the merge request's past says nothing:
// one of another line of commits.
func TestFocusHistoryUnrelated(t *testing.T) {
	r := historyRepo(t)
	asBob(r)
	r.Git("checkout", "-q", "--orphan", "other")
	r.Commit("Start over", map[string]string{"billing/billing.go": billingSrc(1, 1)})
	rv := reviewWith(t, r, "other")
	if got := focusNames(rv); !slices.Equal(got, []string{"billing.Refund", "billing.Charge"}) {
		t.Errorf("focus = %q", got)
	}
	for _, f := range rv.Focus {
		if f.History != nil {
			t.Errorf("%s = %+v", f.Name, f.History)
		}
	}
}

func TestJudge(t *testing.T) {
	for _, tc := range []struct {
		name    string
		h       SymbolHistory
		authors int
		factor  float64
		notes   []string
	}{
		{"one fix is noise", SymbolHistory{Edits: 1, Fixes: 1}, 1, 1, nil},
		{"few fixes among many edits", SymbolHistory{Edits: 12, Fixes: 2}, 1, 1, nil},
		{"fix-prone", SymbolHistory{Edits: 7, Fixes: 3}, 1, 1 + fixTerm*3/7, []string{"3 of its 7 edits were fixes"}},
		{"unknown authorship", SymbolHistory{FirstEdit: true, Departed: 1}, 1, 1, nil},
		{"familiar", SymbolHistory{Known: true, Familiarity: 0.6}, 1, 1, nil},
		{"knows little", SymbolHistory{Known: true, Familiarity: 0.12}, 1, 1 + unfamiliarTerm, []string{"its author knows 12% of it"}},
		{"several authors", SymbolHistory{Known: true, FirstEdit: true}, 2, 1 + firstEditTerm, []string{"first edit here by its authors"}},
		{"everything", SymbolHistory{Edits: 2, Fixes: 2, Known: true, FirstEdit: true, Departed: 0.9}, 1, maxFactor,
			[]string{"2 of its 2 edits were fixes", "first edit here by its author", "who knows it has left"}},
	} {
		h := tc.h
		h.judge(tc.authors)
		if h.Factor != tc.factor || !slices.Equal(h.Notes, tc.notes) {
			t.Errorf("%s: factor %v, notes %q; want %v, %q", tc.name, h.Factor, h.Notes, tc.factor, tc.notes)
		}
	}
}
