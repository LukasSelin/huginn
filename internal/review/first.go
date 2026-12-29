package review

import (
	"cmp"
	"slices"
	"strings"

	"huginn/internal/ast"
	"huginn/internal/semdiff"
)

const (
	// FocusShown is how many edits of existing code the reports list in
	// the focus, and how many changes reaching outside the process, before
	// they count the rest.
	FocusShown = 6

	// DiffLines is how many lines of diff the focus shows unless told
	// otherwise, the unchanged lines around the changed ones included:
	// about two screens, to be read in one go.
	DiffLines = 120
)

// How much a hunk matters. What the function does comes before how it does
// it: a changed decision, way out or effect before straight-line code, and
// the call that takes the function outside the process before both.
const (
	rankNone    = iota // nothing but comments and blank lines
	rankPlain          // straight-line code, or code that only moved
	rankPaths          // a step of the function's flow, or the declaration's first line
	rankOutside        // the call leaving for the outside
)

// readFirst gives each item of the focus that changes a declaration the
// lines it changes there, and marks the hunks to read first over the whole
// focus: at most lines of them, so that a reader knows where to stop.
//
// The items a report lists (see FocusShown) come in their order. Each gets
// the hunk that matters most in it before any gets a second, and hunks that
// change what a function does are taken before those that do not. Hunks that
// change only comments are never first.
func readFirst(fs []Focus, r *semdiff.Report, ps []Paths, d *diffs, lines int) {
	flows := map[int]*Paths{}
	for i := range ps {
		flows[ps[i].Change] = &ps[i]
	}
	for i := range fs {
		f := &fs[i]
		if f.Change < 0 {
			continue
		}
		c := r.Changes[f.Change]
		if f.Diff = d.of(c); f.Diff != nil {
			f.Diff.rank(c, flows[f.Change], outsideCalls(*f))
		}
	}

	listed := listedDiffs(fs)
	left := lines
	take := func(d *Diff, atLeast int) bool {
		h := d.next(atLeast, left)
		if h == nil {
			return false
		}
		h.First = true
		d.Shown += h.changed()
		left -= len(h.Lines)
		return true
	}
	for _, atLeast := range []int{rankPaths, rankPlain} {
		for _, d := range listed {
			if d.Shown == 0 {
				take(d, atLeast)
			}
		}
	}
	for _, atLeast := range []int{rankPaths, rankPlain} {
		for _, d := range listed {
			for take(d, atLeast) {
			}
		}
	}
}

// listedDiffs returns the diffs of the items the reports list, in order.
func listedDiffs(fs []Focus) []*Diff {
	var out []*Diff
	n := map[FocusKind]int{}
	for i := range fs {
		f := &fs[i]
		n[f.Kind]++
		if (f.Kind == FocusBehavior || f.Kind == FocusExternal) && n[f.Kind] > FocusShown {
			continue
		}
		if f.Diff != nil {
			out = append(out, f.Diff)
		}
	}
	return out
}

// next returns the hunk that matters most of those not taken yet, of equals
// the one adding the most lines and then the first, that ranks at least
// atLeast and has at most lines lines, or nil when there is none.
func (d *Diff) next(atLeast, lines int) *DiffHunk {
	var best *DiffHunk
	for i := range d.Hunks {
		h := &d.Hunks[i]
		if h.First || h.rank < atLeast || len(h.Lines) > lines {
			continue
		}
		if best == nil || cmp.Or(cmp.Compare(h.rank, best.rank), cmp.Compare(h.count(LineAdded), best.count(LineAdded))) > 0 {
			best = h
		}
	}
	return best
}

// outsideCalls returns the lines of f's file on which f itself makes the
// first call of a path out of the process.
func outsideCalls(f Focus) map[int]bool {
	out := map[int]bool{}
	for _, c := range f.Capabilities {
		if len(c.Path) > 1 && c.Path[1].Path == f.Path {
			out[c.Path[1].Line] = true
		}
	}
	return out
}

// rank tells how much each hunk of c's diff matters, by the steps of its
// flow p, if it has one, that the change adds, edits or removes and by the
// lines it calls outside from.
func (d *Diff) rank(c semdiff.Change, p *Paths, outside map[int]bool) {
	olds, news := changedSteps(p)
	if c.Flags.Has(ast.SignatureChanged) {
		olds[c.OldLine], news[c.Line] = true, true
	}
	for i := range d.Hunks {
		h := &d.Hunks[i]
		h.rank = rankNone
		for _, l := range h.Lines {
			h.rank = max(h.rank, l.rank(olds, news, outside))
		}
		if h.replaced {
			h.rank = min(h.rank, rankPlain) // what replaces it says what the function does now
		}
	}
}

// rank is how much a line matters: nothing when it is as it was.
func (l DiffLine) rank(olds, news, outside map[int]bool) int {
	switch text := strings.TrimSpace(l.Text); {
	case l.Op == LineSame, text == "" || strings.HasPrefix(text, "//"):
		return rankNone
	case l.Op == LineAdded && outside[l.New]:
		return rankOutside
	case l.Op == LineAdded && news[l.New], l.Op == LineRemoved && olds[l.Old]:
		return rankPaths
	}
	return rankPlain
}

// changedSteps returns the lines, before and after the change, of the steps
// of a flow it changes. A step that moved into a function the change adds
// is read there, and a new function has no step more changed than another.
func changedSteps(p *Paths) (olds, news map[int]bool) {
	olds, news = map[int]bool{}, map[int]bool{}
	if p == nil || p.Kind == PathsNew {
		return olds, news
	}
	for _, s := range p.Steps {
		switch s.Mark {
		case StepAdded, StepEdited, StepRenested:
			news[s.Line] = true
		case StepRemoved:
			olds[s.Line] = true
		case StepSame, StepMoved, StepMovedEdited:
		}
	}
	return olds, news
}

// Reading is how much of the merge request's diff the focus shows to read
// first: Shown of the lines it changes.
type Reading struct{ Shown, Changed int }

// readingOf counts the changed lines the focus shows. They are counted by
// declaration and the report's by file, where a line moved counts twice,
// so there are never more.
func readingOf(r *semdiff.Report, fs []Focus) Reading {
	out := Reading{Changed: r.Added + r.Removed}
	var seen []int
	for _, f := range fs {
		if f.Diff != nil && !slices.Contains(seen, f.Change) {
			seen = append(seen, f.Change)
			out.Shown += f.Diff.Shown
		}
	}
	return out
}
