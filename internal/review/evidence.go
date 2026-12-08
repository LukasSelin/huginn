package review

import (
	"fmt"
	"path"
	"strings"

	"huginn/internal/ast"
	"huginn/internal/semdiff"
)

// TestEvidence is what the tests say of a function or method the merge
// request adds or edits: whether any test calls it, and whether those
// tests, or any test of its package, changed with it. An edit that adds
// behavior while no test changed is one no test was written for.
type TestEvidence struct {
	// Calling counts the test declarations that call the symbol at the
	// head, and Changed those of them the merge request adds or edits.
	// Nearby says the merge request adds or edits a test in the symbol's
	// directory.
	Calling, Changed int
	Nearby           bool

	// Factor is what the evidence adds to the item's rank among the items
	// of its kind, as SymbolHistory.Factor does: 1 when the tests say
	// nothing against it. Note says what they say, or is empty: "no test
	// calls it directly", "2 of the 5 tests calling it changed with it".
	Factor float64
	Note   string
}

// How much missing tests move an item: most when no test calls it and none
// of its package changed either; less when tests nearby changed, since
// they may reach it through its callers, and then only for new code and
// for an edit that adds branches, as a helper that only shrinks or moves
// is what the tests of its callers cover; and when tests call it but none
// changed although the edit added branches.
const (
	untestedTerm = 0.3
	indirectTerm = 0.15
	unmovedTerm  = 0.2
)

// factor is what to multiply an item's weight by: 1 without evidence.
func (e *TestEvidence) factor() float64 {
	if e == nil {
		return 1
	}
	return e.Factor
}

// changed is what the whole merge request changed, in or out of the
// review's scope.
type changed struct {
	all      []ast.Change
	tests    map[place]bool  // the test declarations it adds or edits, where the head declares them
	testDirs map[string]bool // the directories holding them
}

// whatChanged diffs every file of the merge request.
func whatChanged(in semdiff.Input) *changed {
	var olds, news []*ast.File
	for _, fd := range in.Files {
		if fd.Old != nil {
			olds = append(olds, fd.Old)
		}
		if fd.New != nil {
			news = append(news, fd.New)
		}
	}
	ch := &changed{all: ast.Diff(olds, news), tests: map[place]bool{}, testDirs: map[string]bool{}}
	for _, c := range ch.all {
		if s := c.New; s != nil && isTestFile(s.Path) {
			ch.tests[place{s.Path, s.StartLine}] = true
			ch.testDirs[path.Dir(s.Path)] = true
		}
	}
	return ch
}

func isTestFile(p string) bool { return strings.HasSuffix(p, "_test.go") }

// evidence returns what the tests say of the function or method c adds or
// edits, or nil for anything else, a deletion and a test.
func (ch *changed) evidence(c semdiff.Change) *TestEvidence {
	if c.Symbol != "func" && c.Symbol != "method" || c.Flags.Has(ast.Deleted) || isTestFile(c.Path) {
		return nil
	}
	e := &TestEvidence{Factor: 1, Nearby: ch.testDirs[path.Dir(c.Path)]}
	for _, cl := range c.Callers {
		if !cl.Test {
			continue
		}
		e.Calling++
		if ch.tests[place{cl.Path, cl.Line}] {
			e.Changed++
		}
	}
	e.judge(c.Flags.Has(ast.Added), c.ComplexityAfter > c.ComplexityBefore)
	return e
}

// judge sets the factor and the note from what was counted, for a function
// that is new (added) or whose edit added branches (grew).
func (e *TestEvidence) judge(added, grew bool) {
	switch {
	case e.Calling == 0 && !e.Nearby:
		e.Factor += untestedTerm
		e.Note = "no test calls it, and no test of its package changed"
	case e.Calling == 0 && (added || grew):
		e.Factor += indirectTerm
		e.Note = "no test calls it directly"
	case e.Calling == 0:
	case e.Changed > 0:
		e.Note = fmt.Sprintf("%d of the %s calling it changed with it", e.Changed, plural(e.Calling, "test"))
	case grew && !added:
		e.Factor += unmovedTerm
		e.Note = fmt.Sprintf("gains branches, but none of the %s calling it changed", plural(e.Calling, "test"))
	}
}
