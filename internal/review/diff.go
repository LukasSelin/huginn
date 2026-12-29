package review

import (
	"go/scanner"
	"go/token"
	"slices"
	"strings"

	"huginn/internal/ast"
	"huginn/internal/git"
	"huginn/internal/semdiff"
)

// Diff is the lines a change edits in one declaration, in the order of the
// code. The declaration's two sides are compared wherever they are, so one
// the change moves or renames shows the lines edited on the way rather than
// all of it twice. Lines only indented or aligned anew are not changed,
// but for those within a string.
type Diff struct {
	Hunks []DiffHunk

	// Changed counts the lines added and removed over all hunks, and Shown
	// those in the hunks marked First. Lines that only moved to a
	// declaration the change adds count in neither.
	Changed, Shown int
}

// DiffHunk is a run of changed lines with a few unchanged ones around it.
type DiffHunk struct {
	// First says the hunk is among those to read first in the whole
	// review; the others are left to be asked for.
	First bool

	// Within are the lines enclosing the hunk, outermost first, from the
	// declaration's own: what a reader would scroll up for. It is empty for
	// a hunk starting with the declaration.
	Within []string

	Lines []DiffLine

	rank     int  // how much the hunk matters: see rankPlain and the others
	replaced bool // it only removes lines, of a run cut before those that replace them
}

// The ops of a hunk's lines.
const (
	LineSame    = " " // on both sides
	LineAdded   = "+"
	LineRemoved = "-"

	// LineMoved stands for a run of removed lines found as they were, one
	// after the other, in a declaration the change adds: its text says how
	// many and where.
	LineMoved = ">"
)

// DiffLine is one line of a hunk.
type DiffLine struct {
	Op       string // LineSame, LineAdded, LineRemoved or LineMoved
	Old, New int    // its number on each side; 0 on the side it is not on
	Text     string // without the indentation all lines of the hunk share
}

// count returns how many lines of a hunk have the given op.
func (h *DiffHunk) count(op string) int {
	n := 0
	for _, l := range h.Lines {
		if l.Op == op {
			n++
		}
	}
	return n
}

// changed counts the lines a hunk adds and removes.
func (h *DiffHunk) changed() int { return h.count(LineAdded) + h.count(LineRemoved) }

const (
	// diffContext is how many unchanged lines a hunk shows on either side
	// of a change.
	diffContext = 2

	// A run of more than maxHunk lines, such as a new function, is cut into
	// hunks of minHunk to maxHunk lines, so that the lines that matter can
	// be read without the rest.
	minHunk, maxHunk = 8, 20

	// minMoved is the fewest removed lines, those of only punctuation
	// aside, found together in an added declaration to say they moved
	// there: two may well be an "if err != nil" that was not kept.
	minMoved = 3

	// maxDiffCells bounds the table lines are matched with. A larger
	// declaration, a generated table perhaps, reads as replaced whole.
	maxDiffCells = 4 << 20
)

// source is one side of a declaration: its lines, the first being line
// start of its file, and what each is compared by.
type source struct {
	start int
	lines []string
	keys  []string
}

// diffs finds the lines the report's changes edit in the files they are in.
type diffs struct {
	olds, news map[string]side
	added      []addition             // outside test files
	places     map[string][]addedLine // where in them a line with a key is
}

// addition is a declaration the change adds: its name, without the
// package's, and the keys of its lines, those of only punctuation left out.
type addition struct {
	name string
	keys []string
}

// addedLine is a line of an addition, both as indexes.
type addedLine struct{ decl, line int }

// side is one side of a file: its symbols and its lines.
type side struct {
	file  *ast.File
	lines []string
}

func newDiffs(files []git.FileDiff, r *semdiff.Report) *diffs {
	d := &diffs{olds: map[string]side{}, news: map[string]side{}, places: map[string][]addedLine{}}
	for _, fd := range files {
		if fd.Old != nil {
			d.olds[fd.OldPath] = side{fd.Old, strings.Split(string(fd.OldSource), "\n")}
		}
		if fd.New != nil {
			d.news[fd.NewPath] = side{fd.New, strings.Split(string(fd.NewSource), "\n")}
		}
	}
	for _, c := range r.Changes {
		if !c.Flags.Has(ast.Added) || strings.HasSuffix(c.Path, "_test.go") {
			continue
		}
		_, name, _ := strings.Cut(c.Name, ".")
		a := addition{name: name}
		for _, key := range d.news[c.Path].declaration(c.Line).keys {
			if telling(key) {
				d.places[key] = append(d.places[key], addedLine{len(d.added), len(a.keys)})
				a.keys = append(a.keys, key)
			}
		}
		d.added = append(d.added, a)
	}
	return d
}

// declaration returns the source of the declaration starting at a line,
// whole lines of it. It is empty when nothing is declared there.
func (s side) declaration(line int) source {
	if s.file == nil {
		return source{}
	}
	for _, sym := range s.file.Symbols {
		if sym.StartLine == line && sym.EndLine <= len(s.lines) {
			lines := s.lines[line-1 : sym.EndLine]
			return source{start: line, lines: lines, keys: lineKeys(lines)}
		}
	}
	return source{}
}

// of returns the lines c edits, nil for a deletion, of which there is
// nothing left to read, and for a change that edits none.
func (d *diffs) of(c semdiff.Change) *Diff {
	if c.Flags.Has(ast.Deleted) {
		return nil
	}
	cur := d.news[c.Path].declaration(c.Line)
	var old source
	if !c.Flags.Has(ast.Added) {
		old = d.olds[c.OldPath].declaration(c.OldLine)
		if len(old.lines) == 0 {
			return nil
		}
	}
	if len(cur.lines) == 0 {
		return nil
	}
	hunks := hunksOf(d.foldMoved(matchLines(old, cur), old), old, cur)
	if len(hunks) == 0 {
		return nil
	}
	out := &Diff{Hunks: hunks}
	for i := range hunks {
		out.Changed += hunks[i].changed()
	}
	return out
}

// foldMoved puts one LineMoved in place of each run of removed lines, of
// old, that a declaration the change adds holds as they were, so that an
// extraction reads as what is left and what is called instead.
func (d *diffs) foldMoved(lines []DiffLine, old source) []DiffLine {
	var out []DiffLine
	for i := 0; i < len(lines); {
		n, to := d.movedFrom(lines[i:], old)
		if n == 0 {
			out = append(out, lines[i])
			i++
			continue
		}
		l := lines[i]
		text := l.Text[:indent(l.Text)] + "… " + plural(n, "line") + " now in " + to
		out = append(out, DiffLine{Op: LineMoved, Old: l.Old, Text: text})
		i += n
	}
	return out
}

// movedFrom returns how many of the first lines were removed and are, one
// after the other but for those of only punctuation, in a declaration the
// change adds, and its name: the one holding the most of them, 0 when none
// holds minMoved.
func (d *diffs) movedFrom(lines []DiffLine, old source) (n int, to string) {
	if lines[0].Op != LineRemoved {
		return 0, ""
	}
	for _, at := range d.places[old.keys[lines[0].Old-old.start]] {
		a := d.added[at.decl]
		k, found := 0, 0
		for ; k < len(lines) && lines[k].Op == LineRemoved; k++ {
			key := old.keys[lines[k].Old-old.start]
			if !telling(key) {
				continue
			}
			if at.line+found == len(a.keys) || a.keys[at.line+found] != key {
				break
			}
			found++
		}
		if found >= minMoved && k > n {
			n, to = k, a.name
		}
	}
	return n, to
}

// lineKeys returns what each line of a declaration is compared by: the line
// without its indentation and, unless it holds a string or a rune, with the
// runs of spaces gofmt aligns columns by folded into one. A line starting
// within a string is compared as it is.
func lineKeys(lines []string) []string {
	inString := stringLines(lines)
	out := make([]string, len(lines))
	for i, l := range lines {
		switch out[i] = strings.TrimSpace(l); {
		case inString[i]:
			out[i] = l
		case !strings.ContainsAny(l, "\"`'"):
			out[i] = strings.Join(strings.Fields(l), " ")
		}
	}
	return out
}

// stringLines returns the lines, by index, that start within a string.
func stringLines(lines []string) map[int]bool {
	src := []byte(strings.Join(lines, "\n"))
	fset := token.NewFileSet()
	file := fset.AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	out := map[int]bool{}
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok != token.STRING {
			continue
		}
		for k := range strings.Count(lit, "\n") {
			out[file.Line(pos)+k] = true // counted from 1, so the line after
		}
	}
}

// matchLines aligns the lines of old and cur that have the same key, and
// lists the lines of both in order, those removed before those added.
func matchLines(old, cur source) []DiffLine {
	a, b := old.keys, cur.keys
	var out []DiffLine
	var added []DiffLine
	flush := func() {
		out = append(out, added...)
		added = nil
	}
	i, j := 0, 0
	step := func(toI, toJ int) { // the lines before a match, or the end
		for ; i < toI; i++ {
			out = append(out, DiffLine{Op: LineRemoved, Old: old.start + i, Text: old.lines[i]})
		}
		for ; j < toJ; j++ {
			added = append(added, DiffLine{Op: LineAdded, New: cur.start + j, Text: cur.lines[j]})
		}
		flush()
	}
	for _, m := range common(a, b) {
		step(m[0], m[1])
		out = append(out, DiffLine{Op: LineSame, Old: old.start + i, New: cur.start + j, Text: cur.lines[j]})
		i, j = i+1, j+1
	}
	step(len(a), len(b))
	return out
}

// common returns the pairs of indexes at which a and b are matched, both
// ascending: what they start and end with alike, and between those the
// matching that keeps the most, a line of only punctuation counting for
// less, so that a brace does not hold apart what was rewritten around it.
func common(a, b []string) [][2]int {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	var out [][2]int
	for i := range head {
		out = append(out, [2]int{i, i})
	}
	for _, m := range heaviest(a[head:len(a)-tail], b[head:len(b)-tail]) {
		out = append(out, [2]int{m[0] + head, m[1] + head})
	}
	for k := tail; k > 0; k-- {
		out = append(out, [2]int{len(a) - k, len(b) - k})
	}
	return out
}

// heaviest returns the common subsequence of a and b of the most weight,
// by lineWeight, or none when they are too long to compare.
func heaviest(a, b []string) [][2]int {
	n, m := len(a), len(b)
	if n == 0 || m == 0 || n > maxDiffCells/m {
		return nil
	}
	best := make([]int32, (n+1)*(m+1)) // of a[i:] and b[j:]
	at := func(i, j int) *int32 { return &best[i*(m+1)+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			w := max(*at(i+1, j), *at(i, j+1))
			if a[i] == b[j] {
				w = max(w, *at(i+1, j+1)+lineWeight(a[i]))
			}
			*at(i, j) = w
		}
	}
	var out [][2]int
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[i] == b[j] && *at(i, j) == *at(i+1, j+1)+lineWeight(a[i]):
			out = append(out, [2]int{i, j})
			i, j = i+1, j+1
		case *at(i, j) == *at(i+1, j):
			i++
		default:
			j++
		}
	}
	return out
}

// lineWeight is how much matching a line says: little for one of only
// punctuation, such as a closing brace.
func lineWeight(s string) int32 {
	if telling(s) {
		return 4
	}
	return 1
}

// telling reports whether a line holds a letter or a digit.
func telling(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r == '_' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r > 127
	})
}

// hunksOf cuts the compared lines of a declaration into hunks: each run of
// changed lines with diffContext lines around it, those that touch joined,
// and long ones cut again.
func hunksOf(lines []DiffLine, old, cur source) []DiffHunk {
	var out []DiffHunk
	for at := 0; at < len(lines); {
		lo := at
		for lo < len(lines) && lines[lo].Op == LineSame {
			lo++
		}
		if lo == len(lines) {
			break
		}
		hi := lo // the last changed line of the hunk
		for k := lo; k < len(lines) && k <= hi+2*diffContext+1; k++ {
			if lines[k].Op != LineSame {
				hi = k
			}
		}
		from, to := max(at, lo-diffContext), min(len(lines), hi+1+diffContext)
		whole := DiffHunk{Lines: lines[from:to]}
		for _, part := range cutLong(whole.Lines) {
			h := DiffHunk{Within: enclosing(part, old, cur), Lines: dedent(part)}
			h.replaced = h.count(LineAdded) == 0 && whole.count(LineAdded) > 0
			if h.changed()+h.count(LineMoved) > 0 {
				out = append(out, h)
			}
		}
		at = to
	}
	return out
}

// cutLong cuts a run of more than maxHunk lines into parts of minHunk to
// maxHunk lines, after a blank line if there is one, else before the line
// indented the least.
func cutLong(lines []DiffLine) [][]DiffLine {
	var out [][]DiffLine
	for len(lines) > maxHunk {
		cut, best := maxHunk, 1<<30
		for k := minHunk; k <= maxHunk; k++ {
			cost := 1 + indent(lines[k].Text)
			if strings.TrimSpace(lines[k-1].Text) == "" {
				cost = 0
			}
			if closes(lines[k].Text) {
				cost += 1 << 10 // keep a block's end with it
			}
			if cost <= best {
				cut, best = k, cost
			}
		}
		out = append(out, lines[:cut])
		lines = lines[cut:]
	}
	return append(out, lines)
}

// closes reports whether a line starts by closing a block or a list.
func closes(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && strings.ContainsAny(s[:1], "})]")
}

// indent counts the tabs a line starts with.
func indent(s string) int { return len(s) - len(strings.TrimLeft(s, "\t")) }

// dedent returns the lines without the tabs they all start with.
func dedent(lines []DiffLine) []DiffLine {
	least := -1
	for _, l := range lines {
		if n := indent(l.Text); strings.TrimSpace(l.Text) != "" && (least < 0 || n < least) {
			least = n
		}
	}
	out := slices.Clone(lines)
	for i, l := range out {
		out[i].Text = l.Text[min(max(least, 0), indent(l.Text)):]
	}
	return out
}

// enclosing returns the lines of a declaration enclosing the first line a
// hunk changes, outermost first, but for those the hunk shows.
func enclosing(hunk []DiffLine, old, cur source) []string {
	first := max(0, slices.IndexFunc(hunk, func(l DiffLine) bool { return l.Op != LineSame }))
	s, number := cur, func(l DiffLine) int { return l.New }
	if hunk[first].New == 0 {
		s, number = old, func(l DiffLine) int { return l.Old }
	}
	at := number(hunk[first]) - s.start
	top := at // the first line of the hunk, on that side
	for _, l := range hunk[:first] {
		if n := number(l); n > 0 {
			top = min(top, n-s.start)
		}
	}
	if top <= 0 {
		return nil
	}
	out := []string{opener(s.lines[0])}
	for _, i := range s.openers(at) {
		if o := opener(s.lines[i]); o != "" && i < top {
			out = append(out, o)
		}
	}
	return out
}

// openers returns the lines, by index, opening the blocks that line at is
// in, outermost first, but for the declaration's own: those above it that
// are indented less, as gofmt indents what a block holds. The case of a
// switch comes with the switch, which is indented the same.
func (s source) openers(at int) []int {
	var out []int
	depth, inCase := indent(s.lines[at]), isCase(s.lines[at])
	if strings.TrimSpace(s.lines[at]) == "" || closes(s.lines[at]) {
		depth++
	}
	for i := at - 1; i > 0 && depth > 0; i-- {
		text, n := strings.TrimSpace(s.lines[i]), indent(s.lines[i])
		if text == "" || strings.HasPrefix(text, "//") {
			continue
		}
		if n < depth || inCase && n == depth && isSwitch(text) {
			out = append(out, i)
			depth, inCase = n, isCase(text)
		}
	}
	slices.Reverse(out)
	return out
}

// opener is a line opening a block without its braces: "else" of
// "} else {".
func opener(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "}")
	return strings.TrimSpace(strings.TrimSuffix(s, "{"))
}

func isCase(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "case ") || s == "default:"
}

func isSwitch(s string) bool {
	return strings.HasPrefix(s, "switch ") || strings.HasPrefix(s, "select ")
}
