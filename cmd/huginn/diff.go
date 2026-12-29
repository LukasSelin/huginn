package main

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"huginn/internal/review"
)

// withinWidth is how many characters of each line enclosing a hunk the
// reports print.
const withinWidth = 70

// readingText says how much of the diff the focus shows: "34 of the 571
// lines it changes are shown here, those to read first", or "" when it
// shows none.
func readingText(rv *review.Review) string {
	if rv.Reading.Shown == 0 {
		return ""
	}
	return fmt.Sprintf("%d of the %s it changes are shown here, those to read first", rv.Reading.Shown, plural(rv.Reading.Changed, "line"))
}

// withinText names the lines enclosing a hunk: "func (r *Repo) Walk(…) › for
// _, c := range commits", or "" for a hunk starting with the declaration.
func withinText(h review.DiffHunk) string {
	var out []string
	for _, w := range h.Within {
		if utf8.RuneCountInString(w) > withinWidth {
			w = string([]rune(w)[:withinWidth-1]) + "…"
		}
		out = append(out, w)
	}
	return strings.Join(out, " › ")
}

// restText says how many of an item's changed lines are not shown, or "".
func restText(d *review.Diff) string {
	rest := d.Changed - d.Shown
	switch {
	case rest == 0:
		return ""
	case d.Shown == 0:
		return plural(rest, "changed line") + " not shown"
	}
	return fmt.Sprintf("%s not shown", plural(rest, "more changed line"))
}

// diffOf returns the diff to show under an item: none when the focus shows
// no lines at all, as with -diff 0.
func diffOf(rv *review.Review, f review.Focus) *review.Diff {
	if rv.Reading.Shown == 0 {
		return nil
	}
	return f.Diff
}

// diff prints the lines of an item to read first, indented by in: each
// hunk after the lines enclosing it, every line with its number after the
// change, then how many changed lines are left out.
func (p *printer) diff(d *review.Diff, in string) {
	if d == nil {
		return
	}
	for _, h := range d.Hunks {
		if !h.First {
			continue
		}
		if w := withinText(h); w != "" {
			p.printf("%s     @ %s\n", in, w)
		}
		for _, l := range h.Lines {
			n := ""
			if l.New > 0 {
				n = fmt.Sprint(l.New)
			}
			line := fmt.Sprintf("%s%5s %s %s", in, n, l.Op, strings.ReplaceAll(l.Text, "\t", "    "))
			p.printf("%s\n", strings.TrimRight(line, " "))
		}
	}
	if rest := restText(d); rest != "" {
		p.printf("%s     … %s\n", in, rest)
	}
}

// diff writes the lines of an item to read first as a diff under its list
// item, which in indents, then how many changed lines are left out.
func (m *markdown) diff(d *review.Diff, in string) {
	if d == nil {
		return
	}
	if d.Shown > 0 {
		m.printf("\n%s```diff\n", in)
		for _, h := range d.Hunks {
			if h.First {
				m.hunk(h, in)
			}
		}
		m.printf("%s```\n", in)
	}
	if rest := restText(d); rest != "" {
		m.printf("\n%s%s.\n", in, rest)
	}
	m.printf("\n")
}

// hunk writes a hunk as a unified diff has it, headed by the number of its
// first line after the change, or before it when it only removes lines.
func (m *markdown) hunk(h review.DiffHunk, in string) {
	at := h.Lines[0].Old
	if i := slices.IndexFunc(h.Lines, func(l review.DiffLine) bool { return l.New > 0 }); i >= 0 {
		at = h.Lines[i].New
	}
	m.printf("%s%s\n", in, strings.TrimRight(fmt.Sprintf("@@ line %d @@ %s", at, fenced(withinText(h))), " "))
	for _, l := range h.Lines {
		op := l.Op
		if op == review.LineMoved {
			op = "!" // a changed line, in a diff
		}
		m.printf("%s%s%s\n", in, op, fenced(l.Text))
	}
}

// fenced keeps a line from ending the fenced block it is written in.
func fenced(s string) string { return strings.ReplaceAll(s, "```", "'''") }
