package review

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// steps writes n statements of straight-line code, each unlike the others.
func steps(name string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\t%s%d := %d\n\t_ = %s%d\n", name, i, i, name, i)
	}
	return b.String()
}

// The hunk that changes what a function does comes before the one that only
// changes how, though it is further down and the budget holds only one.
func TestReadFirstTakesPathsBeforePlainCode(t *testing.T) {
	src := func(plain, guard string) map[string]string {
		return map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tm := " + plain + "\n" + steps("x", 6) + guard + "\treturn m\n}\n"}
	}
	before, after := src("1", ""), src("2", "\tif n > 9 {\n\t\treturn 9\n\t}\n")

	d := focusOn(t, reviewOf(t, before, after, 8), "a.F").Diff
	if len(d.Hunks) != 2 || d.Hunks[0].First || !d.Hunks[1].First {
		t.Fatalf("with 8 lines:\n%s", written(d))
	}
	if d.Changed != 5 || d.Shown != 3 {
		t.Errorf("shows %d of %d changed lines, want 3 of 5", d.Shown, d.Changed)
	}

	rv := reviewOf(t, before, after, 0)
	if d = focusOn(t, rv, "a.F").Diff; d.Shown != d.Changed {
		t.Errorf("the default leaves lines out:\n%s", written(d))
	}
	if rv.Reading != (Reading{Shown: 5, Changed: 5}) {
		t.Errorf("Reading = %+v, want 5 of 5", rv.Reading)
	}
	if d = focusOn(t, reviewOf(t, before, after, -1), "a.F").Diff; d.Shown != 0 || d.Changed != 5 {
		t.Errorf("with no lines:\n%s", written(d))
	}
}

// Every item gets the hunk that matters most in it before one gets a second.
func TestReadFirstGivesEachItemOneBeforeASecond(t *testing.T) {
	src := func(a, b int) map[string]string {
		f := func(name string, n, k int) string {
			return fmt.Sprintf("func %s(n int) int {\n\tm := %d\n%s\tm += %d\n\treturn m\n}\n\n", name, n, steps("x", 6), n*k)
		}
		return map[string]string{"a/a.go": "package a\n\n" + f("F", a, 2) + f("G", b, 3)}
	}
	rv := reviewOf(t, src(1, 1), src(2, 2), 12)
	for _, name := range []string{"a.F", "a.G"} {
		if d := focusOn(t, rv, name).Diff; len(d.Hunks) != 2 || !d.Hunks[0].First || d.Hunks[1].First {
			t.Errorf("%s:\n%s", name, written(d))
		}
	}
}

// Comments are not read first, however much room there is.
func TestReadFirstLeavesCommentsOut(t *testing.T) {
	src := func(comment string, n int) map[string]string {
		return map[string]string{"a/a.go": fmt.Sprintf("package a\n\nfunc F() int {\n\t// %s\n%s\treturn %d\n}\n", comment, steps("x", 6), n)}
	}
	d := focusOn(t, reviewOf(t, src("One.", 1), src("Two.", 2), 0), "a.F").Diff
	if len(d.Hunks) != 2 || d.Hunks[0].First || !d.Hunks[1].First {
		t.Errorf("diff:\n%s", written(d))
	}
}

// A function rewritten whole shows what it does now before what it did.
func TestReadFirstShowsWhatReplaces(t *testing.T) {
	src := func(name string) map[string]string {
		var b strings.Builder
		for i := range 15 {
			fmt.Fprintf(&b, "\tif n == %d {\n\t\treturn %s%d\n\t}\n", i, name, i)
		}
		return map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n" + b.String() + "\treturn 0\n}\n"}
	}
	d := focusOn(t, reviewOf(t, src("x"), src("y"), maxHunk), "a.F").Diff
	first := slices.IndexFunc(d.Hunks, func(h DiffHunk) bool { return h.First })
	if first < 0 || d.Hunks[first].count(LineAdded) == 0 {
		t.Errorf("diff:\n%s", written(d))
	}
	for _, h := range d.Hunks {
		if len(h.Lines) > maxHunk {
			t.Errorf("a hunk of %d lines, want at most %d", len(h.Lines), maxHunk)
		}
	}
}

// The edits listed are put beside what they are close to, the weightiest
// still first.
func TestFocusBeside(t *testing.T) {
	src := func(n int) map[string]string {
		f := func(name string, k int, calls string) string {
			return "func " + name + "() {\n" + strings.Repeat("\tn++\n", 1+k*n) + calls + "}\n\n"
		}
		return map[string]string{
			"a/a.go": "package a\n\nvar n int\n\n" + f("Big", 9, "\tcallee()\n") + f("sameFile", 2, ""),
			"a/b.go": "package a\n\n" + f("callee", 1, ""),
			"c/c.go": "package c\n\nvar n int\n\n" + f("Elsewhere", 8, ""),
		}
	}
	rv := reviewOf(t, src(0), src(1), 0)
	var got []string
	for _, f := range rv.Focus {
		got = append(got, f.Name)
	}
	// By weight alone, c.Elsewhere would come second.
	if want := []string{"a.Big", "a.callee", "a.sameFile", "c.Elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("focus = %q, want %q", got, want)
	}
}

// An edit that only moves code into a function it adds weighs as little as
// a move, however much it moves.
func TestFocusExtractionWeighsAsAMove(t *testing.T) {
	const guards = "\tif n > 9 {\n\t\tn = 9\n\t}\n\tif n < 0 {\n\t\tn = 0\n\t}\n\tif n == 5 {\n\t\tn = 6\n\t}\n"
	rv := reviewOf(t,
		map[string]string{
			"a/a.go": "package a\n\nfunc Extracted(n int) int {\n" + guards + "\treturn n\n}\n",
			"b/b.go": "package b\n\nfunc Edited(n int) int {\n\treturn n\n}\n",
		},
		map[string]string{
			"a/a.go": "package a\n\nfunc Extracted(n int) int {\n\tn = clamp(n)\n\treturn n\n}\n\nfunc clamp(n int) int {\n" + guards + "\treturn n\n}\n",
			"b/b.go": "package b\n\nfunc Edited(n int) int {\n\tn++\n\treturn n\n}\n",
		}, 0)
	if len(rv.Focus) != 2 || rv.Focus[0].Name != "b.Edited" || rv.Focus[1].Name != "a.Extracted" {
		t.Errorf("focus = %+v, want b.Edited before a.Extracted", rv.Focus)
	}
}
