package review

import (
	"context"
	"fmt"
	"strings"
	"time"

	"huginn/internal/ast"
	"huginn/internal/git"
	"huginn/internal/health"
	"huginn/internal/knowledge"
	"huginn/internal/lineage"
	"huginn/internal/semdiff"
)

// SymbolHistory is what the indexed history says of a symbol the merge
// request edits, as it was before the merge request: up to the merge base,
// so the change under review counts for nothing in it.
type SymbolHistory struct {
	// Edits counts the revisions that changed the symbol after the one
	// that added it, and Fixes those of them whose message reads as a bug
	// fix or a revert (see health.ReadIntent).
	Edits, Fixes int

	// Known says the history tells who knows the symbol, and who wrote the
	// merge request. Familiarity is then the share, 0 to 1, of the
	// knowledge of the symbol that the merge request's authors hold (see
	// package knowledge), Departed the share held by others who had left
	// when the merge request was written, and FirstEdit that none of the
	// authors changed the symbol before.
	Known       bool
	Familiarity float64
	Departed    float64
	FirstEdit   bool

	// Factor is what the history multiplies the item's rank by among the
	// items of its kind, from 1, where it says nothing, to maxFactor.
	// Notes say why it is above 1, one note for each reason: "3 of its 7
	// edits were fixes", "first edit here by its author".
	Factor float64
	Notes  []string
}

// What the history must show to move an item, and by how much. A symbol is
// fix-prone with at least minFixes fixes making up at least minFixShare of
// its edits; an author is unfamiliar holding less than unfamiliar of the
// knowledge of it; and the knowledge has left when those who departed hold
// more than half of it. The terms add up, so the factor stays between 1
// and maxFactor and size and reach still decide most of the order.
const (
	minFixes    = 2
	minFixShare = 0.25
	unfamiliar  = 0.2

	fixTerm        = 0.5 // times the share of fixes
	firstEditTerm  = 0.3
	unfamiliarTerm = 0.15
	departedTerm   = 0.2
	maxFactor      = 1 + fixTerm + firstEditTerm + departedTerm
)

// factor is what to multiply an item's weight by: 1 without a history.
func (s *SymbolHistory) factor() float64 {
	if s == nil {
		return 1
	}
	return s.Factor
}

// judge sets the factor and the notes from what was counted, for a merge
// request with the given number of authors.
func (s *SymbolHistory) judge(authors int) {
	who := "its author"
	if authors > 1 {
		who = "its authors"
	}
	s.Factor = 1
	if s.Fixes >= minFixes && float64(s.Fixes) >= minFixShare*float64(s.Edits) {
		s.Factor += fixTerm * float64(s.Fixes) / float64(s.Edits)
		s.Notes = append(s.Notes, fmt.Sprintf("%d of its %s were fixes", s.Fixes, plural(s.Edits, "edit")))
	}
	if !s.Known {
		return
	}
	switch {
	case s.FirstEdit:
		s.Factor += firstEditTerm
		s.Notes = append(s.Notes, "first edit here by "+who)
	case s.Familiarity < unfamiliar:
		s.Factor += unfamiliarTerm
		knows := "knows"
		if authors > 1 {
			knows = "know"
		}
		s.Notes = append(s.Notes, fmt.Sprintf("%s %s %.0f%% of it", who, knows, 100*s.Familiarity))
	}
	if s.Departed > 0.5 {
		s.Factor += departedTerm
		s.Notes = append(s.Notes, "who knows it has left")
	}
}

// past reads the indexed history as it was at the merge base of a review.
type past struct {
	h      *lineage.History
	cutoff int       // position of the last revision at or before the merge base
	at     time.Time // when the merge request was written: its latest commit

	headIndexed bool             // the history holds the merge request's own commits
	authors     []string         // of the merge request
	model       *knowledge.Model // fed the events up to cutoff of the symbols asked for
	before      map[place]string // the key of the symbol declared at a place at the merge base
	after       map[place]string // and at the head
	seen        map[lineage.ID]*SymbolHistory
}

// place is where a symbol is declared in one tree.
type place struct {
	path string
	line int
}

// newPast returns the history h as it was before the merge request rv, or
// nil when h is nil, empty or holds nothing at or before the merge base.
func newPast(ctx context.Context, repo *git.Repo, h *lineage.History, rv *Review, in semdiff.Input) (*past, error) {
	if h == nil || h.Revisions() == 0 {
		return nil, nil
	}
	last, err := cutoff(ctx, repo, h, rv.MergeBase)
	if err != nil || last < 0 {
		return nil, err
	}
	authors, err := repo.Authors(ctx, git.Options{Branch: rv.MergeBase + ".." + rv.HeadHash})
	if err != nil {
		return nil, err
	}
	p := &past{
		h: h, cutoff: last, model: knowledge.New(h),
		before: places(semdiff.TreeBefore(in.Tree, in.Files)), after: places(in.Tree),
		seen: map[lineage.ID]*SymbolHistory{},
	}
	_, p.at = h.RevisionAt(last)
	for _, a := range authors {
		p.authors = append(p.authors, a.Name)
		if a.Last.After(p.at) {
			p.at = a.Last
		}
	}
	_, p.headIndexed = h.Position(rv.HeadHash)
	return p, nil
}

// cutoff returns the position in h of the last revision that came before
// the merge request: the merge base, or, when the history follows another
// line than the one it is on, its latest ancestor there. It returns -1
// when h holds none of them.
func cutoff(ctx context.Context, repo *git.Repo, h *lineage.History, mergeBase string) (int, error) {
	if i, ok := h.Position(mergeBase); ok {
		return i, nil
	}
	ancestors, err := repo.Commits(ctx, git.Options{Branch: mergeBase})
	if err != nil {
		return -1, err
	}
	last := -1
	for _, sha := range ancestors {
		if i, ok := h.Position(sha); ok {
			last = max(last, i)
		}
	}
	return last, nil
}

// places maps where each symbol of files is declared to its key.
func places(files []*ast.File) map[place]string {
	out := map[place]string{}
	for _, f := range files {
		for _, s := range f.Symbols {
			out[place{s.Path, s.StartLine}] = s.Key
		}
	}
	return out
}

// of returns what the history says of the symbol c edits, or nil: for new
// code, for a symbol the history does not know, and without a history.
func (p *past) of(c semdiff.Change) *SymbolHistory {
	if p == nil || c.Flags.Has(ast.Added) {
		return nil
	}
	sym, events := p.find(c)
	if sym == nil {
		return nil
	}
	if s, ok := p.seen[sym.ID]; ok {
		return s
	}
	s := &SymbolHistory{}
	for i, e := range events {
		if i == 0 && e.Old == nil {
			continue // the revision that added it
		}
		s.Edits++
		if p.fixed(e) {
			s.Fixes++
		}
	}
	p.knowledge(sym, events, s)
	s.judge(len(p.authors))
	p.seen[sym.ID] = s
	return s
}

// find returns the history's symbol for the one c edits, with its events
// up to the merge base, or nil when the history has none. The history
// knows a symbol by where it is at its last revision: where the head has
// it when the history holds the merge request's commits, where the merge
// base has it otherwise. Both are tried, the likelier first.
func (p *past) find(c semdiff.Change) (*lineage.Symbol, []lineage.Event) {
	var tries [2]place
	if !c.Flags.Has(ast.Deleted) {
		tries[0] = place{c.Path, c.Line}
	}
	if c.OldPath != "" {
		tries[1] = place{c.OldPath, c.OldLine}
	}
	keys := [2]map[place]string{p.after, p.before}
	order := []int{1, 0}
	if p.headIndexed {
		order = []int{0, 1}
	}
	for _, i := range order {
		key, ok := keys[i][tries[i]]
		if !ok {
			continue
		}
		sym := p.h.Lookup(tries[i].path, key)
		if sym == nil {
			continue
		}
		if events := p.upTo(sym.Events); len(events) > 0 {
			return sym, events
		}
	}
	return nil, nil
}

// upTo returns the events, oldest first, of the revisions up to the cutoff.
func (p *past) upTo(events []lineage.Event) []lineage.Event {
	for i, e := range events {
		if pos, ok := p.h.Position(e.SHA); !ok || pos > p.cutoff {
			return events[:i]
		}
	}
	return events
}

// fixed reports whether the revision of e was a bug fix or a revert.
func (p *past) fixed(e lineage.Event) bool {
	pos, _ := p.h.Position(e.SHA)
	intent := health.ReadIntent(p.h.MessageAt(pos))
	return intent == health.Fix || intent == health.Revert
}

// knowledge sets on s who knows sym after events: the share of the merge
// request's authors, the share of those who had left when it was written,
// and whether this is the authors' first edit of it. It leaves s alone when
// the merge request has no authors or nobody is known to know the symbol.
func (p *past) knowledge(sym *lineage.Symbol, events []lineage.Event, s *SymbolHistory) {
	var old *ast.Symbol
	for i := range events {
		e := &events[i]
		cur := e.New != nil && !strings.HasSuffix(e.New.Path, "_test.go")
		p.model.Apply(sym.ID, e, old, cur)
		old = nil
		if cur {
			old = e.New
		}
	}
	ws := p.model.Weights(sym.ID)
	total := knowledge.Total(ws)
	if len(p.authors) == 0 || total <= 0 {
		return
	}
	mine := map[int]bool{}
	for _, name := range p.authors {
		if a, ok := p.model.Author(name); ok {
			mine[a] = true
		}
	}
	s.Known, s.FirstEdit = true, true
	for _, e := range events {
		if a, ok := p.model.Author(e.Author); ok && mine[a] {
			s.FirstEdit = false
		}
	}
	for _, w := range ws {
		switch {
		case mine[w.Author]:
			s.Familiarity += w.W / total
		case p.model.Departed(w.Author, p.at):
			s.Departed += w.W / total
		}
	}
}
