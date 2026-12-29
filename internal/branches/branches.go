// Package branches compares the unmerged branches of a repository with each
// other: which of them change the same symbols, and which change a symbol
// that another starts to rely on. Git merges the second kind without a
// conflict, since the edits are in different places, and the result may not
// build or may do something neither branch meant.
package branches

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"huginn/internal/ast"
	"huginn/internal/git"
	"huginn/internal/semdiff"
)

// Options says which branches to compare.
type Options struct {
	// Base is the revision the branches are to be merged into; the
	// repository's default branch when empty.
	Base string

	// Names, if not empty, keeps only the pairs with one of these branches.
	// A name without its remote stands for the remote's branch too.
	Names []string

	// Limit is how many branches to compare at most: the named ones, then
	// those committed to most recently. 0 is all of them.
	Limit int
}

// Report is how the unmerged branches of a repository get along.
type Report struct {
	Base     string    // the revision the branches are to be merged into
	Branches []string  // the branches compared
	Landed   []string  // unmerged branches without a symbol change that Base lacks
	Skipped  []Skipped // branches that could not be compared
	Omitted  int       // branches left out by Options.Limit
	Pairs    []Pair    // the most serious first

	// ParseErrors holds the syntax errors in the files compared, whose
	// changes and references may be missing.
	ParseErrors []error
}

// Skipped is a branch that could not be compared.
type Skipped struct {
	Branch string
	Err    error
}

// Relation is how two branches get along.
type Relation uint8

const (
	// Conflict is two branches changing the same symbol differently.
	Conflict Relation = iota + 1
	// Risk is one branch changing what the other starts to refer to.
	Risk
	// Stacked is one branch containing the other, so that they are not
	// alternatives to each other.
	Stacked
	// Independent is no interaction found, which does not prove that
	// there is none.
	Independent
)

func (r Relation) String() string {
	switch r {
	case Conflict:
		return "conflict"
	case Risk:
		return "risk"
	case Stacked:
		return "stacked"
	case Independent:
		return "independent"
	}
	return "unknown"
}

// Pair is two branches compared.
type Pair struct {
	A, B     string // for a stacked pair, A contains B
	Relation Relation
	Overlaps []Overlap // by A's order of files and lines
	Risks    []Break   // those that break the build first
}

// Overlap is a symbol both branches change, and not to the same thing.
type Overlap struct {
	A, B Edit

	// Duplicate reports that both branches add the symbol.
	Duplicate bool
}

// Edit is what one branch does to a symbol.
type Edit struct {
	Name  string // qualified with the package name: "store.(*DB).Load"
	Flags ast.ChangeFlags
	Path  string
	Line  int
}

// Break is a symbol, or a field of a struct type, that one branch changes
// and the other starts to refer to, or an interface that it starts to
// implement.
type Break struct {
	Changer, User string // branches

	Name   string // as it was before Changer's change: "store.Open", "store.Config.Path"
	Change string // "deletes", "renames", "changes the signature of", ...

	// Breaking reports that code written against the old symbol may not
	// build any more; otherwise the symbol only does something else.
	Breaking bool

	// Implements reports that Uses are types that implement the interface
	// as it was before the change, and may not any more.
	Implements bool

	Uses []Use
}

// Use is a declaration the user's branch adds or edits, and that refers to
// the changed symbol only since.
type Use struct {
	Name        string
	Path        string
	Line        int
	Approximate bool // matched by name only, without knowing the type
}

// Compare compares the branches of repo that are not merged into
// opts.Base, two by two.
func Compare(ctx context.Context, repo *git.Repo, opts Options) (*Report, error) {
	if opts.Base == "" {
		b, err := repo.DefaultBranch(ctx)
		if err != nil {
			return nil, err
		}
		opts.Base = b
	}
	all, err := repo.Unmerged(ctx, opts.Base)
	if err != nil {
		return nil, err
	}
	rep := &Report{Base: opts.Base}
	if len(all) == 0 && len(opts.Names) == 0 {
		return rep, nil
	}
	ld, err := newLoader(ctx, repo, opts.Base)
	if err != nil {
		return nil, err
	}
	rep.ParseErrors = ld.parseErrors

	named := func(b git.Branch) bool {
		return slices.Contains(opts.Names, b.Name) || slices.Contains(opts.Names, b.Short)
	}
	for _, n := range opts.Names {
		if !slices.ContainsFunc(all, func(b git.Branch) bool { return n == b.Name || n == b.Short }) {
			return nil, fmt.Errorf("%s is not a branch with commits that %s lacks", n, opts.Base)
		}
	}
	// The named branches first, so that the limit leaves them in.
	slices.SortStableFunc(all, func(a, b git.Branch) int { return first(named(a)) - first(named(b)) })

	sides, err := rep.load(ctx, ld, all, opts.Limit)
	if err != nil {
		return nil, err
	}
	if err := rep.compare(ctx, ld, sides, named, len(opts.Names) > 0); err != nil {
		return nil, err
	}
	rep.ParseErrors = append(rep.ParseErrors, ld.branchErrors()...)
	return rep, nil
}

// first sorts what holds before what does not.
func first(holds bool) int {
	if holds {
		return 0
	}
	return 1
}

// load reads up to limit of the branches, 0 for all, filing those there is
// nothing to compare of under the report's other lists.
func (rep *Report) load(ctx context.Context, ld *loader, all []git.Branch, limit int) ([]*side, error) {
	heads, err := ld.commits(ctx, all)
	if err != nil {
		return nil, err
	}
	heads = dropCopies(heads)
	if limit > 0 && len(heads) > limit {
		rep.Omitted = len(heads) - limit
		heads = heads[:limit]
	}
	var sides []*side
	for _, h := range heads {
		s, err := ld.side(ctx, h, ld.base)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		switch {
		case err != nil:
			rep.Skipped = append(rep.Skipped, Skipped{h.Name, err})
		case len(s.changes) == 0:
			rep.Landed = append(rep.Landed, h.Name)
		default:
			rep.Branches = append(rep.Branches, h.Name)
			sides = append(sides, s)
		}
	}
	return sides, nil
}

// dropCopies leaves out every branch whose counterpart, the local branch
// or a remote's of the same name, has all its commits.
func dropCopies(heads []head) []head {
	var out []head
	for i, h := range heads {
		copied := slices.ContainsFunc(heads, func(o head) bool {
			return o.Name != h.Name && o.Short == h.Short && o.commits[h.Head] && o.Head != h.Head
		}) || slices.ContainsFunc(heads[:i], func(o head) bool {
			return o.Short == h.Short && o.Head == h.Head
		})
		if !copied {
			out = append(out, h)
		}
	}
	return out
}

// compare fills in the pairs, only those with a named branch if onlyNamed.
func (rep *Report) compare(ctx context.Context, ld *loader, sides []*side, named func(git.Branch) bool, onlyNamed bool) error {
	for i, a := range sides {
		for _, b := range sides[i+1:] {
			if onlyNamed && !named(a.Branch) && !named(b.Branch) {
				continue
			}
			p, err := ld.pair(ctx, a, b)
			if err != nil {
				return err
			}
			rep.Pairs = append(rep.Pairs, p)
		}
	}
	slices.SortStableFunc(rep.Pairs, func(a, b Pair) int { return cmp.Compare(a.Relation, b.Relation) })
	return nil
}

// pair compares two branches.
func (ld *loader) pair(ctx context.Context, a, b *side) (Pair, error) {
	switch {
	case a.commits[b.Head]:
		return Pair{A: a.Name, B: b.Name, Relation: Stacked}, nil
	case b.commits[a.Head]:
		return Pair{A: b.Name, B: a.Name, Relation: Stacked}, nil
	}
	if a.shares(b.head) {
		// They have unmerged commits in common, which are no disagreement
		// between them: compare what each did since.
		sa, err := ld.side(ctx, a.head, b.Head)
		if err != nil {
			return Pair{}, fmt.Errorf("comparing %s: %w", a.Name, err)
		}
		sb, err := ld.side(ctx, b.head, a.Head)
		if err != nil {
			return Pair{}, fmt.Errorf("comparing %s: %w", b.Name, err)
		}
		a, b = sa, sb
	}
	p := Pair{A: a.Name, B: b.Name, Relation: Independent, Overlaps: overlaps(a, b)}
	p.Risks = append(breaks(a, b), breaks(b, a)...)
	slices.SortStableFunc(p.Risks, func(x, y Break) int { return first(x.Breaking) - first(y.Breaking) })
	switch {
	case len(p.Overlaps) > 0:
		p.Relation = Conflict
	case len(p.Risks) > 0:
		p.Relation = Risk
	}
	return p, nil
}

// overlaps returns the symbols a and b both change, leaving out those they
// change to the same thing.
func overlaps(a, b *side) []Overlap {
	var out []Overlap
	for _, ca := range a.changes {
		seen := map[*change]bool{}
		for _, id := range ca.ids() {
			cb := b.byID[id]
			if cb == nil || seen[cb] || ca.same(cb) {
				continue
			}
			seen[cb] = true
			out = append(out, Overlap{A: ca.edit(), B: cb.edit(), Duplicate: ca.Old == nil && cb.Old == nil})
		}
	}
	return out
}

// breaks returns what changer changes and user starts to refer to.
func breaks(changer, user *side) []Break {
	var out []Break
	add := func(b Break, now, was []semdiff.Use) {
		if b.Uses = user.started(now, was); len(b.Uses) > 0 {
			b.Changer, b.User = changer.Name, user.Name
			out = append(out, b)
		}
	}
	for _, c := range changer.changes {
		if c.Old == nil {
			continue // nobody else can refer to it yet
		}
		if verb, breaking := c.effect(); verb != "" {
			add(Break{Name: qualified(c.Old), Change: verb, Breaking: breaking},
				symbolUses(user.now, c), symbolUses(user.was, c))
		}
		if verb := methodEffect(c.Members); verb != "" && c.New != nil {
			if uses := user.implements(c); len(uses) > 0 {
				out = append(out, Break{Changer: changer.Name, User: user.Name, Name: qualified(c.Old),
					Change: verb, Breaking: true, Implements: true, Uses: uses})
			}
		}
		for _, m := range c.Members {
			if verb := fieldEffect(m); verb != "" {
				add(Break{Name: qualified(c.Old) + "." + m.Old.Name, Change: verb, Breaking: true},
					user.now.FieldUses(c.Old.Name, m.Old.Name, c.oldPkg),
					user.was.FieldUses(c.Old.Name, m.Old.Name, c.oldPkg))
			}
		}
	}
	return out
}

// symbolUses returns what refers to the symbol c changes, as it was before.
func symbolUses(idx *semdiff.Index, c *change) []semdiff.Use {
	return append(idx.Uses(c.Old, c.oldPkg), idx.ValueUses(c.Old, c.oldPkg)...)
}

// effect says what the change does to code written against the old symbol,
// and whether that may not build any more. It says nothing when only the
// fields of a struct type changed, which matter by the field, or when the
// symbol only moved within its package.
func (c *change) effect() (verb string, breaking bool) {
	switch {
	case c.New == nil:
		return "deletes", true
	case c.Flags.Has(ast.Renamed):
		return "renames", true
	case c.oldPkg != c.newPkg:
		return "moves to another package", true
	case c.Flags.Has(ast.SignatureChanged):
		return "changes the signature of", true
	case c.Flags.Has(ast.BodyChanged) && !isStruct(c.Old):
		return "edits", false
	}
	return "", false
}

func isStruct(s *ast.Symbol) bool {
	return slices.ContainsFunc(s.Members, func(m ast.Member) bool {
		return m.Kind == ast.MemberField || m.Kind == ast.MemberEmbedded
	})
}

// methodEffect says what the member changes of an interface ask of the types
// implementing it, or nothing when they ask no more than before.
func methodEffect(ms []ast.MemberChange) string {
	var added []string
	other := false
	for _, m := range ms {
		if m.New == nil {
			continue // a method no longer needed breaks no implementer
		}
		switch m.New.Kind {
		case ast.MemberMethod:
			if m.Flags.Has(ast.MemberAdded) {
				added = append(added, m.New.Name)
			} else {
				other = true
			}
		case ast.MemberInterface:
			other = true
		case ast.MemberField, ast.MemberEmbedded, ast.MemberTerm:
		}
	}
	switch {
	case other:
		return "changes the methods of"
	case len(added) > 0:
		return "adds " + strings.Join(added, ", ") + " to"
	}
	return ""
}

// fieldEffect says what a member change does to code using the member, if
// it is a struct field and the change can break that code.
func fieldEffect(m ast.MemberChange) string {
	if m.Old == nil || m.Old.Kind != ast.MemberField && m.Old.Kind != ast.MemberEmbedded {
		return ""
	}
	switch {
	case m.Flags.Has(ast.MemberRemoved):
		return "removes field"
	case m.Flags.Has(ast.MemberRenamed):
		return "renames field"
	case m.Flags.Has(ast.MemberRetyped):
		return "retypes field"
	}
	return ""
}
