package review

import (
	"context"
	"slices"
	"strings"
	"testing"

	"huginn/internal/git"
	"huginn/internal/gittest"
)

// shopFunc is a function returning n after extra statements, with an early
// return when branch is set.
func shopFunc(name string, extra int, branch bool) string {
	body := strings.Repeat("\tn++\n", extra)
	if branch {
		body += "\tif n < 0 {\n\t\treturn 0\n\t}\n"
	}
	return "func " + name + "(n int) int {\n" + body + "\treturn n\n}\n"
}

func testOf(names ...string) string {
	src := "package billing\n\nimport \"testing\"\n"
	for _, n := range names {
		src += "\nfunc Test" + n + "(t *testing.T) {\n\tif " + n + "(1) < 0 {\n\t\tt.Fatal()\n\t}\n}\n"
	}
	return src
}

func TestFocusEvidence(t *testing.T) {
	r := gittest.New(t)
	billing := func(extra int, branch bool) string {
		return "package billing\n\n" + shopFunc("Charge", extra, branch) + "\n" + shopFunc("Refund", extra, branch) + "\n" +
			shopFunc("Void", extra, branch) + "\n" + shopFunc("Quote", extra, false)
	}
	r.Commit("Add shop", map[string]string{
		"go.mod":                  "module example.com/shop\n",
		"billing/billing.go":      billing(1, false),
		"billing/billing_test.go": testOf("Charge", "Refund", "Quote"),
		"stock/stock.go":          "package stock\n\n" + shopFunc("Count", 1, false),
	})
	r.Git("checkout", "-q", "-b", "feature")
	// Charge's test changes with it; Refund's and Quote's do not, and only
	// Refund gains a branch; nothing tests Void or stock.Count, whose
	// package has no test at all.
	r.Commit("Guard amounts", map[string]string{
		"billing/billing.go": billing(2, true),
		"billing/billing_test.go": testOf("Charge", "Refund", "Quote") +
			"\nfunc TestChargeNegative(t *testing.T) {\n\tif Charge(-5) != 0 {\n\t\tt.Fatal()\n\t}\n}\n",
		"stock/stock.go": "package stock\n\n" + shopFunc("Count", 2, true),
	})
	repo, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := Build(context.Background(), repo, Options{Base: "master", Head: "feature"})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]TestEvidence{
		"billing.Charge": {Calling: 2, Changed: 1, Nearby: true, Factor: 1, Note: "1 of the 2 tests calling it changed with it"},
		"billing.Refund": {Calling: 1, Nearby: true, Factor: 1 + unmovedTerm, Note: "gains branches, but none of the 1 test calling it changed"},
		"billing.Quote":  {Calling: 1, Nearby: true, Factor: 1},
		"billing.Void":   {Nearby: true, Factor: 1 + indirectTerm, Note: "no test calls it directly"},
		"stock.Count":    {Factor: 1 + untestedTerm, Note: "no test calls it, and no test of its package changed"},
	}
	for _, f := range rv.Focus {
		w, ok := want[f.Name]
		if !ok || f.Evidence == nil || *f.Evidence != w {
			t.Errorf("%s: evidence %+v, want %+v", f.Name, f.Evidence, w)
		}
		delete(want, f.Name)
	}
	if len(want) > 0 {
		t.Errorf("no focus item for %v", want)
	}

	// The four edits with a branch are the same size and nothing calls
	// them, so the tests alone order them; Quote, without one, is smaller.
	if got := focusNames(rv); !slices.Equal(got, []string{"stock.Count", "billing.Refund", "billing.Void", "billing.Charge", "billing.Quote"}) {
		t.Errorf("focus = %q", got)
	}
}

// A type has no test evidence, and neither does a deleted function.
func TestFocusEvidenceOnlyFunctions(t *testing.T) {
	r := gittest.New(t)
	r.Commit("Add shop", map[string]string{
		"go.mod":             "module example.com/shop\n",
		"billing/billing.go": "package billing\n\ntype Bill struct{ N int }\n\n" + shopFunc("Charge", 1, false) + "\n" + shopFunc("Refund", 1, false),
		"web/web.go":         "package web\n\nimport \"example.com/shop/billing\"\n\nfunc Serve() { billing.Charge(billing.Bill{}.N) }\n",
	})
	r.Git("checkout", "-q", "-b", "feature")
	r.Commit("Drop refunds", map[string]string{
		"billing/billing.go": "package billing\n\ntype Bill struct{ N, Cents int }\n\n" + shopFunc("Charge", 1, false),
	})
	repo, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := Build(context.Background(), repo, Options{Base: "master", Head: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Focus) != 2 {
		t.Fatalf("focus = %q", focusNames(rv))
	}
	for _, f := range rv.Focus {
		if f.Evidence != nil {
			t.Errorf("%s has test evidence: %+v", f.Name, f.Evidence)
		}
	}
}
