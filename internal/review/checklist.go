package review

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"huginn/internal/ast"
	"huginn/internal/git"
	"huginn/internal/semdiff"
)

// Checklist is everything a merge request changes, split into the parts to
// check off before approving it: one for each package it changes, and the
// files no declaration of a package covers. Nothing is left out, so a
// reviewer who has been through all of it has seen the whole change.
type Checklist struct {
	// Stack is every package of the codebase with its layer (see Layers),
	// the highest first, then by import path, so that the parts can be shown
	// where they are.
	Stack []StackedPackage

	// Packages are the packages whose code or tests the change touches, or
	// that hold a type it breaks, the lowest layer first: each uses only packages before it, or packages
	// the change leaves alone.
	Packages []PackageCheck

	// Changes say more of each of the report's changes, in its order.
	Changes []ChangeCheck

	// Files are the changed files without a changed declaration: those that
	// are not Go, and Go files where only formatting or comments changed
	// or that are generated.
	Files []FileCheck
}

// StackedPackage is a package on its layer: at the head, or at the merge
// base for one the change removes.
type StackedPackage struct {
	Package string // import path
	Layer   int
}

// PackageCheck is what to check in one package.
type PackageCheck struct {
	Package string // import path
	Layer   int
	New     bool   // the change adds it
	Gone    bool   // the change removes it
	Doc     string // the first sentence of its documentation

	// First and Rest index the report's changes to its code: the few to
	// read first, most important first, and the others in the order of the
	// code. Tests index the changes to its test files.
	First, Rest, Tests []int

	// Notes index the review's focus: what to look at in this package that
	// is no change to a declaration, such as an import it starts.
	Notes []int

	// Outside are the lines changed in its code outside of declarations,
	// such as imports and comments, by file.
	Outside []FileCheck
}

// ChangeCheck is what a reviewer needs to judge one change: what the code
// says it does, the lines changed, and what the tests say of it.
type ChangeCheck struct {
	Doc      string // the comment on the declaration
	Diff     *Diff
	Evidence *TestEvidence
}

// FileCheck is a file to check by its lines.
type FileCheck struct {
	Path, OldPath  string // OldPath is set when the file was renamed
	Added, Removed int
	Binary         bool
	Gone           bool   // the change removes it
	Reason         string // why a Go file changes no declaration: "formatting or comments" or "generated"

	Hunks []DiffHunk
	Left  int // how many changed lines Hunks leaves out, past maxFileLines
}

const (
	// checkFirst is how many changes a part opens with.
	checkFirst = 4

	// maxFileLines bounds the lines shown of a file that is checked by its
	// lines, such as a lock file.
	maxFileLines = 1000
)

// checklist lists what there is to check in rv, whose other parts are
// built.
func checklist(ctx context.Context, repo *git.Repo, rv *Review, rg *git.Range, in semdiff.Input, ch *changed) (*Checklist, error) {
	patch, err := repo.Patch(ctx, rg.Base, rg.Head)
	if err != nil {
		return nil, err
	}
	pkgOf := semdiff.PackagePaths(in.GoMod)
	b := &checker{
		rv: rv, diffs: newDiffs(rg.Files, rv.Report), patch: patch, evidence: ch.evidence,
		was:   newPackageGraph(semdiff.TreeBefore(in.Tree, in.Files), pkgOf).stack(),
		now:   newPackageGraph(in.Tree, pkgOf).stack(),
		parts: map[string]*PackageCheck{}, files: map[string]string{}, shown: map[fileLine]bool{},
	}
	out := &Checklist{Stack: b.stack(), Changes: b.changes()}
	b.readFirst(out.Changes)
	pkgs := map[string]string{} // the package of each file at the head
	for _, f := range in.Tree {
		pkgs[f.Path] = pkgOf(f.Path, f.Package)
	}
	b.notes(pkgs)
	inScope := semdiff.InScope(in.Scope)
	for _, fc := range rg.Changed {
		if inScope(cmp.Or(fc.NewPath, fc.OldPath)) {
			out.Files = append(out.Files, b.file(fc)...)
		}
	}
	for _, f := range in.Tree {
		if p := b.parts[pkgs[f.Path]]; p != nil && p.Doc == "" && !isTestFile(f.Path) {
			p.Doc = f.Doc
		}
	}
	for _, p := range b.parts {
		out.Packages = append(out.Packages, *p)
	}
	slices.SortFunc(out.Packages, func(a, b PackageCheck) int {
		return cmp.Or(cmp.Compare(a.Layer, b.Layer), cmp.Compare(a.Package, b.Package))
	})
	return out, nil
}

// checker splits a review into the parts of its checklist.
type checker struct {
	rv       *Review
	diffs    *diffs
	patch    map[string][]git.PatchHunk
	evidence func(semdiff.Change) *TestEvidence
	was, now map[string]int           // the layer of each package at the merge base and the head
	parts    map[string]*PackageCheck // by import path
	files    map[string]string        // the package of each file with a changed declaration
	shown    map[fileLine]bool        // the lines of the comments on added declarations, shown as their Doc
}

type fileLine struct {
	path string
	line int
}

// stack places every package on its layer.
func (b *checker) stack() []StackedPackage {
	var out []StackedPackage
	for p, l := range b.now {
		out = append(out, StackedPackage{p, l})
	}
	for p, l := range b.was {
		if _, ok := b.now[p]; !ok {
			out = append(out, StackedPackage{p, l})
		}
	}
	slices.SortFunc(out, func(a, b StackedPackage) int {
		return cmp.Or(cmp.Compare(b.Layer, a.Layer), cmp.Compare(a.Package, b.Package))
	})
	return out
}

// part returns the part of the package with the given import path. Its
// external tests belong to it.
func (b *checker) part(pkg string) *PackageCheck {
	pkg = strings.TrimSuffix(pkg, "_test")
	p := b.parts[pkg]
	if p == nil {
		p = &PackageCheck{Package: pkg}
		was, before := b.was[pkg]
		now, after := b.now[pkg]
		p.New, p.Gone = after && !before, before && !after
		if p.Layer = now; !after {
			p.Layer = was
		}
		b.parts[pkg] = p
	}
	return p
}

// changes describes each of the report's changes and puts it in its part.
func (b *checker) changes() []ChangeCheck {
	out := make([]ChangeCheck, len(b.rv.Report.Changes))
	for i, c := range b.rv.Report.Changes {
		p := b.part(c.Package)
		b.files[c.Path] = p.Package
		if c.OldPath != "" {
			b.files[c.OldPath] = p.Package
		}
		if c.Flags.Has(ast.Deleted) {
			old := b.diffs.olds[c.Path]
			doc, _ := comment(old.lines, c.Line)
			out[i] = ChangeCheck{Doc: doc, Diff: removed(old.declaration(c.Line)), Evidence: b.evidence(c)}
		} else {
			doc, n := comment(b.diffs.news[c.Path].lines, c.Line)
			out[i] = ChangeCheck{Doc: doc, Diff: b.diffs.of(c), Evidence: b.evidence(c)}
			if c.Flags.Has(ast.Added) {
				for l := range n {
					b.shown[fileLine{c.Path, c.Line - 1 - l}] = true
				}
			}
		}
		if isTestFile(c.Path) {
			p.Tests = append(p.Tests, i)
		} else {
			p.Rest = append(p.Rest, i)
		}
	}
	return out
}

// removed returns a deleted declaration as a diff, for a reader to see
// what is gone.
func removed(old source) *Diff {
	if len(old.lines) == 0 {
		return nil
	}
	d := &Diff{Hunks: hunksOf(matchLines(old, source{}), old, source{})}
	for i := range d.Hunks {
		d.Changed += d.Hunks[i].changed()
	}
	return d
}

// comment returns the text of the comment lines right above a line,
// counted from 1, and how many lines they are.
func comment(lines []string, line int) (doc string, n int) {
	var out []string
	for i := line - 2; i >= 0 && i < len(lines); i-- {
		text, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "//")
		if !ok {
			break
		}
		n++
		if directive := !strings.HasPrefix(text, " ") && strings.TrimSpace(text) != ""; directive {
			continue // "//go:embed", "//nolint"
		}
		out = append(out, strings.TrimPrefix(text, " "))
	}
	slices.Reverse(out)
	return strings.Join(out, "\n"), n
}

// readFirst moves the changes that matter most in each part from its Rest
// to its First: those the focus ranks, in its order, then the new functions
// no test calls, the largest first.
func (b *checker) readFirst(checks []ChangeCheck) {
	changes := b.rv.Report.Changes
	var order []int
	for _, f := range b.rv.Focus {
		if f.Change >= 0 && !slices.Contains(order, f.Change) {
			order = append(order, f.Change)
		}
	}
	ranked := len(order)
	for i, c := range checks {
		if ev := c.Evidence; ev != nil && ev.Calling == 0 && changes[i].Flags.Has(ast.Added) && !slices.Contains(order[:ranked], i) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order[ranked:], func(x, y int) int {
		return cmp.Compare(changes[y].StmtsAfter, changes[x].StmtsAfter)
	})
	for _, i := range order {
		p := b.part(changes[i].Package)
		if at := slices.Index(p.Rest, i); at >= 0 && len(p.First) < checkFirst {
			p.First = append(p.First, i)
			p.Rest = slices.Delete(p.Rest, at, at+1)
		}
	}
}

// notes puts the items of the focus that are no change to a declaration in
// the part they are about: an import in the package that starts it, and
// anything else where it is declared.
func (b *checker) notes(tree map[string]string) {
	for i, f := range b.rv.Focus {
		if f.Change >= 0 {
			continue
		}
		pkg := cmp.Or(b.files[f.Path], tree[f.Path])
		if from, _, ok := strings.Cut(f.Name, " → "); ok && f.Kind == FocusDependency {
			pkg = from
		}
		if pkg != "" {
			p := b.part(pkg)
			p.Notes = append(p.Notes, i)
		}
	}
}

// file returns the file as one to check by its lines, or, when a part
// covers it, puts the lines outside of its declarations there.
func (b *checker) file(fc git.FileChange) []FileCheck {
	f := FileCheck{Path: fc.NewPath, Added: fc.Added, Removed: fc.Removed, Binary: fc.Binary, Gone: fc.NewPath == ""}
	if f.Gone {
		f.Path = fc.OldPath
	} else if fc.OldPath != "" && fc.OldPath != fc.NewPath {
		f.OldPath = fc.OldPath
	}
	hunks := b.patch[f.Path]
	pkg, covered := b.files[f.Path]
	if !covered {
		for _, n := range b.rv.Report.Noise {
			if n.Path == f.Path {
				f.Reason = n.Reason
			}
		}
		f.show(hunks)
		return []FileCheck{f}
	}
	if isTestFile(f.Path) {
		return nil
	}
	old := b.diffs.olds[cmp.Or(f.OldPath, f.Path)].file
	covers := func(l git.PatchLine) bool {
		if l.Op == '-' {
			return declares(old, l.Old)
		}
		return declares(b.diffs.news[f.Path].file, l.New) || b.shown[fileLine{f.Path, l.New}]
	}
	if hunks = uncovered(hunks, covers); len(hunks) > 0 {
		f.Added, f.Removed = 0, 0
		for _, h := range hunks {
			for _, l := range h {
				f.count(l.Op)
			}
		}
		f.show(hunks)
		p := b.part(pkg)
		p.Outside = append(p.Outside, f)
	}
	return nil
}

func (f *FileCheck) count(op byte) {
	switch op {
	case '+':
		f.Added++
	case '-':
		f.Removed++
	}
}

// show sets the hunks to show, up to maxFileLines lines of them.
func (f *FileCheck) show(hunks []git.PatchHunk) {
	n := 0
	for _, h := range hunks {
		var out DiffHunk
		for _, l := range h {
			if n++; n <= maxFileLines {
				out.Lines = append(out.Lines, DiffLine{Op: string(l.Op), Old: l.Old, New: l.New, Text: l.Text})
			} else if l.Op != ' ' {
				f.Left++
			}
		}
		if len(out.Lines) > 0 {
			f.Hunks = append(f.Hunks, out)
		}
	}
}

// uncovered returns the hunks changing a line that is not blank and that
// covers does not hold for, with only the lines it does not hold for.
func uncovered(hunks []git.PatchHunk, covers func(git.PatchLine) bool) []git.PatchHunk {
	var out []git.PatchHunk
	for _, h := range hunks {
		h = slices.DeleteFunc(slices.Clone(h), covers)
		if slices.ContainsFunc(h, func(l git.PatchLine) bool { return l.Op != ' ' && telling(l.Text) }) {
			out = append(out, h)
		}
	}
	return out
}

// declares reports whether a line is in one of the file's declarations.
func declares(f *ast.File, line int) bool {
	return f != nil && slices.ContainsFunc(f.Symbols, func(s *ast.Symbol) bool { return s.StartLine <= line && line <= s.EndLine })
}
