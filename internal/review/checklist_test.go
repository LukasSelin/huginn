package review

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"huginn/internal/git"
	"huginn/internal/gittest"
)

// listed builds the checklist of the branch feature into master.
func listed(t *testing.T, before, after map[string]string, gone ...string) *Review {
	t.Helper()
	r := gittest.New(t)
	r.Commit("root", before)
	r.Git("checkout", "-q", "-b", "feature")
	for _, p := range gone {
		r.Git("rm", "-q", filepath.FromSlash(p))
	}
	r.Commit("change", after)
	repo, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := Build(context.Background(), repo, Options{Checklist: true})
	if err != nil {
		t.Fatal(err)
	}
	return rv
}

func TestChecklist(t *testing.T) {
	rv := listed(t, map[string]string{
		"go.mod":             "module example.com/shop\n",
		"README.md":          "one\n",
		"idle/idle.go":       "package idle\n",
		"old/old.go":         "package old\n\n// Drop goes.\nfunc Drop() int { return 1 }\n",
		"billing/billing.go": "// Package billing charges. It is small.\npackage billing\n\nfunc Charge(n int) int { return n }\n",
		"billing/note.go":    "package billing\n\n// Rate is it.\nconst Rate = 1\n",
	}, map[string]string{
		"README.md":               "two\n",
		"payments/payments.go":    "package payments\n\n// Authorize says whether to pay.\n//\n//nolint:all\nfunc Authorize(n int) bool { return n > 0 }\n\n// Max is the most.\nconst Max = 3\n",
		"billing/billing.go":      "// Package billing charges. It is small.\npackage billing\n\nimport \"example.com/shop/payments\"\n\nfunc Charge(n int) int {\n\tif !payments.Authorize(n) {\n\t\treturn 0\n\t}\n\treturn n\n}\n",
		"billing/note.go":         "package billing\n\n// Rate is that.\nconst Rate = 1\n",
		"billing/billing_test.go": "package billing_test\n\nimport \"testing\"\n\nfunc TestCharge(t *testing.T) {}\n",
	}, "old/old.go")
	c := rv.Checklist

	// Every package is on the map, the unchanged and the removed ones too.
	var stack []string
	for _, p := range c.Stack {
		stack = append(stack, strings.TrimPrefix(p.Package, "example.com/shop/"))
	}
	if !slices.Equal(stack, []string{"billing", "idle", "old", "payments"}) || c.Stack[0].Layer <= c.Stack[3].Layer {
		t.Errorf("stack = %+v", c.Stack)
	}

	names := func(ids []int) string {
		var out []string
		for _, i := range ids {
			out = append(out, rv.Report.Changes[i].Name)
		}
		return strings.Join(out, " ")
	}
	if len(c.Packages) != 3 {
		t.Fatalf("packages = %+v", c.Packages)
	}
	old, pay, bill := c.Packages[0], c.Packages[1], c.Packages[2]
	if old.Package != "example.com/shop/old" || !old.Gone || names(append(old.First, old.Rest...)) != "old.Drop" {
		t.Errorf("old = %+v", old)
	}
	if pay.Package != "example.com/shop/payments" || !pay.New || names(pay.First) != "payments.Authorize" || names(pay.Rest) != "payments.Max" {
		t.Errorf("payments = %+v", pay)
	}
	// The comments on new declarations come with them, not again outside.
	for _, f := range pay.Outside {
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				if strings.HasPrefix(l.Text, "//") {
					t.Errorf("payments outside shows %q", l.Text)
				}
			}
		}
	}
	if bill.Doc != "Package billing charges." || names(bill.First) != "billing.Charge" || names(bill.Tests) != "billing_test.TestCharge" {
		t.Errorf("billing = %+v: first %s, tests %s", bill, names(bill.First), names(bill.Tests))
	}
	if len(bill.Notes) != 1 || rv.Focus[bill.Notes[0]].Kind != FocusDependency {
		t.Errorf("billing notes = %v", bill.Notes)
	}
	if len(bill.Outside) != 1 || bill.Outside[0].Added != 2 || bill.Outside[0].Removed != 0 {
		t.Errorf("billing outside = %+v", bill.Outside)
	}

	checks := map[string]ChangeCheck{}
	for i, ch := range c.Changes {
		checks[rv.Report.Changes[i].Name] = ch
	}
	if a := checks["payments.Authorize"]; a.Doc != "Authorize says whether to pay.\n" || a.Diff == nil || a.Evidence == nil {
		t.Errorf("Authorize = %+v", a)
	}
	// What is removed is there to be read.
	if d := checks["old.Drop"]; d.Doc != "Drop goes." || d.Diff == nil || d.Diff.Changed != 1 || d.Diff.Hunks[0].Lines[0].Op != LineRemoved {
		t.Errorf("Drop = %+v", d)
	}

	var files []string
	for _, f := range c.Files {
		files = append(files, f.Path+" "+f.Reason)
	}
	if len(files) != 2 || files[0] != "README.md " || !strings.HasPrefix(files[1], "billing/note.go ") || len(files[1]) < 20 || c.Files[0].Added != 1 || len(c.Files[0].Hunks) != 1 {
		t.Errorf("files = %q", files)
	}
}

// Every file of a merge request is somewhere on its checklist, and a long
// one says how much of it is left out.
func TestChecklistLeavesNothingOut(t *testing.T) {
	rv := listed(t, map[string]string{"go.mod": "module m\n"}, map[string]string{
		"go.sum": strings.Repeat("x\n", maxFileLines+7),
		"a.go":   "package m\n\nvar A, B = 1, 2\n",
		"doc.go": "// Package m is it.\npackage m\n",
	})
	c := rv.Checklist
	seen := map[string]bool{}
	for _, p := range c.Packages {
		for _, i := range slices.Concat(p.First, p.Rest, p.Tests) {
			seen[rv.Report.Changes[i].Path] = true
		}
	}
	for _, f := range c.Files {
		seen[f.Path] = true
		if f.Path == "go.sum" && f.Left != 7 {
			t.Errorf("go.sum leaves out %d lines, want 7", f.Left)
		}
	}
	for _, p := range []string{"a.go", "doc.go", "go.sum"} {
		if !seen[p] {
			t.Errorf("%s is not on the checklist", p)
		}
	}
}
