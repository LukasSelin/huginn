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

// as makes name the author of the commits that follow.
func as(r *gittest.Repo, name string) {
	r.Git("config", "user.name", name)
	r.Git("config", "user.email", strings.ToLower(name)+"@example.com")
}

func asBob(r *gittest.Repo) {
	r.Git("checkout", "-q", "-b", "feature")
	as(r, "Bob")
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
	// Bob's own fix and edits count for nothing. Bob wrote none of the
	// commits before his, so every edit is his first: the review says so
	// once, and no item says it or moves by it.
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
			!slices.Equal(charge.Notes, []string{"2 of its 3 edits were fixes"}) {
			t.Errorf("indexed %s: Charge = %+v", indexed, charge)
		}
		if want := 1 + fixTerm*2/3; charge.Factor != want {
			t.Errorf("indexed %s: Charge factor = %v, want %v", indexed, charge.Factor, want)
		}
		if refund.Edits != 0 || refund.Fixes != 0 || !refund.Known || !refund.FirstEdit || refund.Factor != 1 || len(refund.Notes) != 0 {
			t.Errorf("indexed %s: Refund = %+v", indexed, refund)
		}
		const note = "the merge request's author wrote none of the indexed commits before it, which follow first parents: " +
			"every edit is a first edit, so that is not noted on each item and ranks none"
		if rv.HistoryNote != note {
			t.Errorf("indexed %s: history note = %q", indexed, rv.HistoryNote)
		}
		if js, err := json.Marshal(rv); err != nil || !bytes.Contains(js, []byte(`"HistoryNote":"the merge request's author wrote none`)) ||
			!bytes.Contains(js, []byte(`"Notes":[]`)) {
			t.Errorf("indexed %s: JSON lacks the history note or Refund's empty notes: %s (%v)", indexed, js, err)
		}
	}
}

// knownRepo is a shop Ada wrote, in which Bob then edited one function,
// Charge or Refund, three times, the last two to fix it when fixes is
// set; on the branch feature he edits both by as much.
func knownRepo(t *testing.T, bobs string, fixes bool) *gittest.Repo {
	r := gittest.New(t)
	r.Commit("Add billing", map[string]string{
		"go.mod":             "module example.com/shop\n",
		"billing/billing.go": billingSrc(1, 1),
		"web/web.go":         webSrc,
	})
	src := func(n int) string {
		if bobs == "Refund" {
			return billingSrc(1, n)
		}
		return billingSrc(n, 1)
	}
	msgs := []string{"Add tax", "Round to cents", "Allow negative amounts"}
	if fixes {
		msgs = []string{"Add tax", "Fix rounding", "fix: negative amounts"}
	}
	as(r, "Bob")
	for i, msg := range msgs {
		r.Commit(msg, map[string]string{"billing/billing.go": src(3 + 2*i)})
	}
	r.Git("checkout", "-q", "-b", "feature")
	after := billingSrc(10, 4)
	if bobs == "Refund" {
		after = billingSrc(4, 10)
	}
	r.Commit("Charge and refund in cents", map[string]string{"billing/billing.go": after})
	return r
}

// An author who edited some of the changed symbols before and not others:
// the first edits are told apart, each says so and moves up, and the
// review has nothing to say of them as a whole.
func TestFocusHistoryFirstEdit(t *testing.T) {
	r := knownRepo(t, "Charge", false)
	if got := focusNames(reviewWith(t, r, "")); !slices.Equal(got, []string{"billing.Charge", "billing.Refund"}) {
		t.Fatalf("focus without history = %q", got)
	}
	rv := reviewWith(t, r, "master")
	if got := focusNames(rv); !slices.Equal(got, []string{"billing.Refund", "billing.Charge"}) {
		t.Fatalf("focus = %q", got)
	}
	refund, charge := rv.Focus[0].History, rv.Focus[1].History
	if refund == nil || !refund.FirstEdit || refund.Factor != 1+firstEditTerm || !slices.Equal(refund.Notes, []string{"first edit here by its author"}) {
		t.Errorf("Refund = %+v", refund)
	}
	if charge == nil || charge.FirstEdit || charge.Familiarity < unfamiliar || charge.Factor != 1 || len(charge.Notes) != 0 {
		t.Errorf("Charge = %+v", charge)
	}
	if rv.HistoryNote != "" {
		t.Errorf("history note = %q, want none", rv.HistoryNote)
	}
}

// A symbol fixed in two of its three edits comes before a first edit of
// the same size and reach.
func TestFocusHistoryFixesOutweighFirstEdit(t *testing.T) {
	r := knownRepo(t, "Refund", true)
	if got := focusNames(reviewWith(t, r, "")); !slices.Equal(got, []string{"billing.Charge", "billing.Refund"}) {
		t.Fatalf("focus without history = %q", got)
	}
	rv := reviewWith(t, r, "master")
	if got := focusNames(rv); !slices.Equal(got, []string{"billing.Refund", "billing.Charge"}) {
		t.Fatalf("focus = %q", got)
	}
	refund, charge := rv.Focus[0].History, rv.Focus[1].History
	if refund == nil || refund.FirstEdit || refund.Factor != 1+fixTerm*2/3 || !slices.Equal(refund.Notes, []string{"2 of its 3 edits were fixes"}) {
		t.Errorf("Refund = %+v", refund)
	}
	if charge == nil || charge.Factor != 1+firstEditTerm || !slices.Equal(charge.Notes, []string{"first edit here by its author"}) {
		t.Errorf("Charge = %+v", charge)
	}
}

// An author with commits in the history who edited none of the changed
// symbols before: every edit is a first edit, said once for the review.
func TestFocusHistoryAllFirstEdits(t *testing.T) {
	r := historyRepo(t)
	as(r, "Bob")
	r.Commit("Add a README", map[string]string{"README": "shop\n"})
	asBob(r)
	rv := reviewWith(t, r, "master")
	for _, f := range rv.Focus {
		if f.History == nil || !f.History.FirstEdit || slices.Contains(f.History.Notes, "first edit here by its author") {
			t.Errorf("%s = %+v", f.Name, f.History)
		}
	}
	if want := "the merge request's author edited none of these symbols before: every edit is a first edit, so that is not noted on each item and ranks none"; rv.HistoryNote != want {
		t.Errorf("history note = %q", rv.HistoryNote)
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
			!slices.Equal(h.Notes, []string{"2 of its 3 edits were fixes", "who knows it has left"}) {
			t.Errorf("indexed %s: %s = %+v", indexed, rv.Focus[0].Name, h)
		}
		if want := 1 + fixTerm*2/3; h != nil && h.Factor != want+departedTerm {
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
	as(r, "Bob")
	r.Commit("Charge in cents", map[string]string{"billing/billing.go": billingSrc(9, 1)})

	for _, indexed := range []string{base, "master", "feature"} {
		rv := reviewWith(t, r, indexed)
		if len(rv.Focus) != 1 || rv.Focus[0].History == nil {
			t.Fatalf("indexed %.7s: focus = %+v", indexed, rv.Focus)
		}
		h := rv.Focus[0].History
		if h.Departed != 0 || !slices.Equal(h.Notes, []string{"2 of its 3 edits were fixes"}) {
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
			!slices.Equal(h.Notes, []string{"2 of its 3 edits were fixes"}) {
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
		apart   bool // a first edit tells the items apart
		factor  float64
		notes   []string
	}{
		{"one fix is noise", SymbolHistory{Edits: 1, Fixes: 1}, 1, true, 1, nil},
		{"few fixes among many edits", SymbolHistory{Edits: 12, Fixes: 2}, 1, true, 1, nil},
		{"fix-prone", SymbolHistory{Edits: 7, Fixes: 3}, 1, true, 1 + fixTerm*3/7, []string{"3 of its 7 edits were fixes"}},
		{"unknown authorship", SymbolHistory{FirstEdit: true, Departed: 1}, 1, true, 1, nil},
		{"familiar", SymbolHistory{Known: true, Familiarity: 0.6}, 1, true, 1, nil},
		{"knows little", SymbolHistory{Known: true, Familiarity: 0.12}, 1, true, 1 + unfamiliarTerm, []string{"its author knows 12% of it"}},
		{"knows little, among first edits", SymbolHistory{Known: true, Familiarity: 0.12}, 1, false, 1 + unfamiliarTerm, []string{"its author knows 12% of it"}},
		{"first edit", SymbolHistory{Known: true, FirstEdit: true}, 1, true, 1 + firstEditTerm, []string{"first edit here by its author"}},
		{"several authors", SymbolHistory{Known: true, FirstEdit: true}, 2, true, 1 + firstEditTerm, []string{"first edit here by its authors"}},
		{"first edit, as every item", SymbolHistory{Known: true, FirstEdit: true}, 1, false, 1, nil},
		{"first edit, as every item, of what has left", SymbolHistory{Known: true, FirstEdit: true, Departed: 0.9}, 1, false, 1 + departedTerm,
			[]string{"who knows it has left"}},
		{"everything", SymbolHistory{Edits: 2, Fixes: 2, Known: true, FirstEdit: true, Departed: 0.9}, 1, true, maxFactor - missingTerm,
			[]string{"2 of its 2 edits were fixes", "first edit here by its author", "who knows it has left"}},
	} {
		h := tc.h
		h.judge(tc.authors, tc.apart)
		if h.Factor != tc.factor || h.Notes == nil || !slices.Equal(h.Notes, tc.notes) {
			t.Errorf("%s: factor %v, notes %q; want %v, %q", tc.name, h.Factor, h.Notes, tc.factor, tc.notes)
		}
	}
	// A clear fix-proneness outweighs a first edit, the weakest that counts
	// ties with it, and knowing little weighs less than never having edited.
	if fixTerm*3/7 <= firstEditTerm || fixTerm*minFixShare < firstEditTerm || unfamiliarTerm >= firstEditTerm {
		t.Errorf("terms out of balance: fixes %v, first edit %v, unfamiliar %v", fixTerm, firstEditTerm, unfamiliarTerm)
	}
}

// pairSrc is a package whose Encode, Decode and Sum have the given numbers
// of statements.
func pairSrc(encode, decode, sum int) string {
	fn := func(name string, n int) string {
		return "func " + name + "(n int) int {\n" + strings.Repeat("\tn++\n", n) + "\treturn n\n}\n"
	}
	return "package codec\n\n" + fn("Encode", encode) + "\n" + fn("Decode", decode) + "\n" + fn("Sum", sum)
}

// A symbol that changed with another in most of its edits, and that the
// merge request leaves alone, is named on the item and lifts it.
func TestFocusHistoryMissingCoChange(t *testing.T) {
	r := gittest.New(t)
	r.Commit("Add codec", map[string]string{"go.mod": "module example.com/codec\n", "codec/codec.go": pairSrc(1, 1, 1)})
	for i := 2; i <= 4; i++ {
		r.Commit("Widen the format", map[string]string{"codec/codec.go": pairSrc(i, i, 1)})
	}
	r.Commit("Count more", map[string]string{"codec/codec.go": pairSrc(4, 4, 2)})
	r.Git("checkout", "-q", "-b", "feature")
	r.Commit("Encode a header", map[string]string{"codec/codec.go": pairSrc(6, 4, 3)})

	rv := reviewWith(t, r, "master")
	byName := map[string]*SymbolHistory{}
	for _, f := range rv.Focus {
		byName[f.Name] = f.History
	}
	enc, sum := byName["codec.Encode"], byName["codec.Sum"]
	if enc == nil || sum == nil {
		t.Fatalf("focus = %q", focusNames(rv))
	}
	want := []CoChange{{Name: "codec.Decode", Path: "codec/codec.go", Line: 11, Together: 3, Edits: 3}}
	if !slices.Equal(enc.Missing, want) || enc.Factor != 1+missingTerm ||
		!slices.Equal(enc.Notes, []string{"usually changes with codec.Decode (3 of its 3 edits), untouched here"}) {
		t.Errorf("Encode = %+v", enc)
	}
	// Sum changed once, with nothing: one commit is no habit.
	if len(sum.Missing) != 0 || sum.Factor != 1 {
		t.Errorf("Sum = %+v", sum)
	}

	// Once the merge request edits Decode too, nothing is missing.
	r.Commit("Decode the header", map[string]string{"codec/codec.go": pairSrc(6, 6, 3)})
	rv = reviewWith(t, r, "master")
	for _, f := range rv.Focus {
		if f.History == nil || len(f.History.Missing) != 0 {
			t.Errorf("%s = %+v, want nothing missing", f.Name, f.History)
		}
	}
}

// A review limited to a scope still knows what the merge request changed
// outside it: a partner edited there is not missing.
func TestFocusHistoryMissingCoChangeScoped(t *testing.T) {
	fn := func(pkg, name string, n int) string {
		return "package " + pkg + "\n\nfunc " + name + "(n int) int {\n" + strings.Repeat("\tn++\n", n) + "\treturn n\n}\n"
	}
	r := gittest.New(t)
	r.Commit("Add codec", map[string]string{"go.mod": "module example.com/codec\n", "enc/enc.go": fn("enc", "Encode", 1), "dec/dec.go": fn("dec", "Decode", 1)})
	for i := 2; i <= 4; i++ {
		r.Commit("Widen the format", map[string]string{"enc/enc.go": fn("enc", "Encode", i), "dec/dec.go": fn("dec", "Decode", i)})
	}
	r.Git("checkout", "-q", "-b", "feature")
	r.Commit("Encode a header", map[string]string{"enc/enc.go": fn("enc", "Encode", 6)})

	scoped := func() *SymbolHistory {
		ctx := context.Background()
		repo, err := git.Open(ctx, r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		h, err := lineage.Build(ctx, repo, lineage.BuildOptions{Options: git.Options{Branch: "master"}})
		if err != nil {
			t.Fatal(err)
		}
		rv, err := Build(ctx, repo, Options{Base: "master", Head: "feature", Scope: []string{"enc"}, History: h})
		if err != nil {
			t.Fatal(err)
		}
		if len(rv.Focus) != 1 || rv.Focus[0].Name != "enc.Encode" || rv.Focus[0].History == nil {
			t.Fatalf("focus = %+v", rv.Focus)
		}
		return rv.Focus[0].History
	}
	if h := scoped(); len(h.Missing) != 1 || h.Missing[0].Name != "dec.Decode" || h.Missing[0].Path != "dec/dec.go" {
		t.Errorf("missing = %+v, want dec.Decode", h.Missing)
	}
	r.Commit("Decode the header", map[string]string{"dec/dec.go": fn("dec", "Decode", 6)})
	if h := scoped(); len(h.Missing) != 0 {
		t.Errorf("missing = %+v, want none once Decode is edited outside the scope", h.Missing)
	}
}
