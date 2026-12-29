package branches

import (
	"context"
	"maps"
	"path"
	"slices"

	"huginn/internal/ast"
	"huginn/internal/git"
	"huginn/internal/semdiff"
)

// head is a branch with the commits the base lacks.
type head struct {
	git.Branch
	commits map[string]bool
}

// shares reports whether two branches have unmerged commits in common.
func (h head) shares(o head) bool {
	for c := range h.commits {
		if o.commits[c] {
			return true
		}
	}
	return false
}

// side is what a branch changes, and what refers to what in the packages it
// touches.
type side struct {
	head
	changes []*change
	byID    map[symbolID]*change // by both identities of the symbol, before and after

	was, now *semdiff.Index              // before and after the branch's changes
	before   map[*ast.Symbol]*ast.Symbol // a changed symbol's old side, by its new one; nil if added
	errs     []error                     // syntax errors
}

// symbolID identifies a declaration whatever file of its package it is in.
type symbolID struct{ pkg, key string }

// change is a symbol change with the import paths of its packages.
type change struct {
	ast.Change
	oldPkg, newPkg string // empty on the side the symbol is absent
}

// ids returns the identities of the symbol, before and after.
func (c *change) ids() []symbolID {
	var out []symbolID
	if c.Old != nil {
		out = append(out, symbolID{c.oldPkg, c.Old.Key})
	}
	if c.New != nil {
		out = append(out, symbolID{c.newPkg, c.New.Key})
	}
	return out
}

// same reports whether c and o leave the same symbol behind.
func (c *change) same(o *change) bool {
	if c.New == nil || o.New == nil {
		return c.New == o.New
	}
	return c.newPkg == o.newPkg && equal(c.New, o.New)
}

// equal reports whether two symbols of one package are the same code in the
// same file. Equal code in two files is declared twice once merged.
func equal(a, b *ast.Symbol) bool {
	return a.Key == b.Key && a.Path == b.Path && a.Signature == b.Signature && a.BodyHash == b.BodyHash
}

func (c *change) edit() Edit {
	s := c.New
	if s == nil {
		s = c.Old
	}
	return Edit{Name: qualified(s), Flags: c.Flags, Path: s.Path, Line: s.StartLine}
}

func qualified(s *ast.Symbol) string { return s.Package + "." + s.QualifiedName() }

// started returns the uses in now by declarations the branch adds or edits
// that are not in was.
func (s *side) started(now, was []semdiff.Use) []Use {
	did := map[*ast.Symbol]bool{}
	for _, u := range was {
		did[u.Caller] = true
	}
	var out []Use
	at := map[*ast.Symbol]int{}
	for _, u := range now {
		old, changed := s.before[u.Caller]
		if !changed || old != nil && did[old] {
			continue
		}
		if i, ok := at[u.Caller]; ok {
			out[i].Approximate = out[i].Approximate && u.Approximate
			continue
		}
		at[u.Caller] = len(out)
		out = append(out, Use{Name: qualified(u.Caller), Path: u.Caller.Path, Line: u.Caller.StartLine, Approximate: u.Approximate})
	}
	return out
}

// implements returns the types that implement the interface c changes, as
// it was before, only since the branch.
func (s *side) implements(c *change) []Use {
	did := map[symbolID]bool{}
	for _, t := range s.was.Implementers(c.Old, c.New, c.oldPkg) {
		did[symbolID{t.Package, t.Type.Key}] = true
	}
	var out []Use
	for _, t := range s.now.Implementers(c.Old, c.New, c.oldPkg) {
		was := symbolID{t.Package, t.Type.Key}
		if ch := s.byID[was]; ch != nil && ch.Old != nil {
			was = symbolID{ch.oldPkg, ch.Old.Key} // the type may be renamed
		}
		if !did[was] {
			out = append(out, Use{Name: qualified(t.Type), Path: t.Type.Path, Line: t.Type.StartLine, Approximate: true})
		}
	}
	return out
}

// loader reads what branches change against one base.
type loader struct {
	repo        *git.Repo
	base        string
	pkgOf       func(path, pkg string) string
	dirs        map[string][]*ast.File     // the base's files, by directory
	symbols     map[symbolID][]*ast.Symbol // and their symbols
	sides       map[[2]string]*side        // by head and where its changes start
	parseErrors []error                    // the base's
}

func newLoader(ctx context.Context, repo *git.Repo, base string) (*loader, error) {
	tree, err := repo.Tree(ctx, base)
	if err != nil {
		return nil, err
	}
	ld := &loader{
		repo: repo, base: base, pkgOf: semdiff.PackagePaths(tree.GoMod), parseErrors: tree.ParseErrors,
		dirs: map[string][]*ast.File{}, symbols: map[symbolID][]*ast.Symbol{}, sides: map[[2]string]*side{},
	}
	for _, f := range tree.Files {
		dir := path.Dir(f.Path)
		ld.dirs[dir] = append(ld.dirs[dir], f)
		for _, s := range f.Symbols {
			id := symbolID{ld.pkgOf(f.Path, f.Package), s.Key}
			ld.symbols[id] = append(ld.symbols[id], s)
		}
	}
	return ld, nil
}

// commits lists what each branch has that the base lacks.
func (ld *loader) commits(ctx context.Context, branches []git.Branch) ([]head, error) {
	var out []head
	for _, b := range branches {
		hashes, err := ld.repo.Commits(ctx, git.Options{Branch: ld.base + ".." + b.Head})
		if err != nil {
			return nil, err
		}
		h := head{b, map[string]bool{}}
		for _, c := range hashes {
			h.commits[c] = true
		}
		out = append(out, h)
	}
	return out, nil
}

// side reads what h changes since it parted from the revision from: the
// base, or a branch it shares unmerged commits with. Changes the base
// already has, because they were squashed or cherry-picked into it, or
// merged from it, are left out.
func (ld *loader) side(ctx context.Context, h head, from string) (*side, error) {
	start, err := ld.repo.MergeBase(ctx, from, h.Head)
	if err != nil {
		return nil, err
	}
	k := [2]string{h.Head, start}
	if s := ld.sides[k]; s != nil {
		return &side{h, s.changes, s.byID, s.was, s.now, s.before, nil}, nil
	}
	rg, err := ld.repo.DiffRange(ctx, start, h.Head)
	if err != nil {
		return nil, err
	}
	s := &side{head: h, byID: map[symbolID]*change{}, before: map[*ast.Symbol]*ast.Symbol{}, errs: rg.ParseErrors}
	ld.sides[k] = s

	var olds, news []*ast.File
	for _, fd := range rg.Files {
		if fd.Old != nil && !fd.Old.Generated {
			addOutsideBodies(fd.Old, fd.OldSource)
			olds = append(olds, fd.Old)
		}
		if fd.New != nil && !fd.New.Generated {
			addOutsideBodies(fd.New, fd.NewSource)
			news = append(news, fd.New)
		}
	}
	for _, ch := range ast.Diff(olds, news) {
		if c := ld.change(ch); !c.repeatable() && !ld.landed(c) {
			s.add(c)
		}
	}
	s.was, s.now = ld.index(olds, news), ld.index(news, olds)
	return s, nil
}

// addOutsideBodies adds to the symbols of f, read from src, what they refer
// to in signatures, type definitions and initializers. A range's files are
// its own, so nobody else sees them change.
func addOutsideBodies(f *ast.File, src []byte) {
	refs := ast.OutsideBodies(f.Path, src)
	for _, s := range f.Symbols {
		s.Refs = append(s.Refs, refs[s.Key].Refs...)
		s.FieldRefs = append(s.FieldRefs, refs[s.Key].FieldRefs...)
	}
}

func (s *side) add(c *change) {
	s.changes = append(s.changes, c)
	for _, id := range c.ids() {
		if s.byID[id] == nil {
			s.byID[id] = c
		}
	}
	if c.New != nil {
		s.before[c.New] = c.Old
	}
}

func (ld *loader) change(ch ast.Change) *change {
	c := &change{Change: ch}
	if ch.Old != nil {
		c.oldPkg = ld.pkgOf(ch.Old.Path, ch.Old.Package)
	}
	if ch.New != nil {
		c.newPkg = ld.pkgOf(ch.New.Path, ch.New.Package)
	}
	return c
}

// repeatable reports whether the change is of init or a blank declaration,
// which a package can have many of and nothing can refer to.
func (c *change) repeatable() bool {
	for _, s := range []*ast.Symbol{c.Old, c.New} {
		if s != nil && (s.Name == "_" || s.Kind == ast.KindFunc && s.Name == "init") {
			return true
		}
	}
	return false
}

// landed reports whether the base already is as c leaves it.
func (ld *loader) landed(c *change) bool {
	if c.New == nil {
		return len(ld.symbols[symbolID{c.oldPkg, c.Old.Key}]) == 0
	}
	is := symbolID{c.newPkg, c.New.Key}
	if c.Old != nil {
		if was := (symbolID{c.oldPkg, c.Old.Key}); was != is && len(ld.symbols[was]) > 0 {
			return false
		}
	}
	for _, s := range ld.symbols[is] {
		if equal(s, c.New) {
			return true
		}
	}
	return false
}

// index indexes the references made in files, one side of a branch's
// changes, instead of in others, the other side. Of the base's other files
// it needs only those in the directories of either side: they declare the
// methods that calls on a receiver resolve to, and types that the branch
// may add methods to.
func (ld *loader) index(files, others []*ast.File) *semdiff.Index {
	replaced, seen := map[string]bool{}, map[string]bool{}
	for _, fs := range [][]*ast.File{files, others} {
		for _, f := range fs {
			replaced[f.Path] = true
		}
	}
	tree := append([]*ast.File(nil), files...)
	for _, p := range slices.Sorted(maps.Keys(replaced)) {
		dir := path.Dir(p)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		for _, b := range ld.dirs[dir] {
			if !replaced[b.Path] {
				tree = append(tree, b)
			}
		}
	}
	return semdiff.NewIndex(tree, ld.pkgOf)
}

// branchErrors returns the syntax errors found in the branches, each once,
// sorted.
func (ld *loader) branchErrors() []error {
	byMsg := map[string]error{}
	for _, s := range ld.sides {
		for _, err := range s.errs {
			byMsg[err.Error()] = err
		}
	}
	var out []error
	for _, msg := range slices.Sorted(maps.Keys(byMsg)) {
		out = append(out, byMsg[msg])
	}
	return out
}
