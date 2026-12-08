package review

import (
	"cmp"
	"context"
	"fmt"
	"slices"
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
	// edits were fixes", "first edit here by its author". A first edit
	// counts and is noted only when it sets the item apart: when it is the
	// authors' first edit of every symbol the review knows, the review
	// says so once (see Review.HistoryNote).
	Factor float64
	Notes  []string

	// Missing are the symbols that usually changed in the same commits as
	// this one and that the merge request leaves alone, those that changed
	// with it most often first: at most maxMissing of them.
	Missing []CoChange `json:",omitempty"`
}

// CoChange is a symbol that changed together with another before the merge
// request: in Together of the other's Edits in the last year of history up
// to the merge base, commits changing many symbols at once aside.
type CoChange struct {
	Name string // qualified with the package name: "web.focusJSON"
	Path string // where the merge base declares it
	Line int

	Together, Edits int
}

// What the history must show to move an item, and by how much. A symbol is
// fix-prone with at least minFixes fixes making up at least minFixShare of
// its edits; an author is unfamiliar holding less than unfamiliar of the
// knowledge of it; and the knowledge has left when those who departed hold
// more than half of it. The terms add up, so the factor stays between 1
// and maxFactor and size and reach still decide most of the order.
//
// That a symbol was often fixed is a fact about the code; that its author
// has not edited it before is one about the index, which sees one author
// for each first-parent commit. So a first edit weighs no more than the
// weakest fix-proneness that counts, fixTerm × minFixShare: any symbol
// noted as fix-prone at least ties with it, and one fixed in 3 of its 7
// edits (0.21) clearly passes it (0.125). An author who has edited the
// symbol but knows little of it is half as far from it as one who never
// did. Those who know it having left weighs the most after the fixes,
// since nobody is there to ask.
const (
	minFixes    = 2
	minFixShare = 0.25
	unfamiliar  = 0.2

	fixTerm        = 0.5 // times the share of fixes
	firstEditTerm  = fixTerm * minFixShare
	unfamiliarTerm = firstEditTerm / 2
	departedTerm   = 0.2
	maxFactor      = 1 + fixTerm + firstEditTerm + departedTerm + missingTerm

	// A symbol usually changes with another when at least minTogether of
	// its edits, and minTogetherShare of them, changed the other too. An
	// edit that leaves such a symbol alone may have forgotten it.
	minTogether      = 3
	minTogetherShare = 0.6
	maxMissing       = 3
	missingTerm      = 0.2
)

// factor is what to multiply an item's weight by: 1 without a history.
func (s *SymbolHistory) factor() float64 {
	if s == nil {
		return 1
	}
	return s.Factor
}

// judge sets the factor and the notes from what was counted, for a merge
// request with the given number of authors. firstEdits says a first edit
// sets an item apart from the others of the review, and so counts.
func (s *SymbolHistory) judge(authors int, firstEdits bool) {
	who := "its author"
	if authors > 1 {
		who = "its authors"
	}
	s.Factor, s.Notes = 1, []string{}
	if s.Fixes >= minFixes && float64(s.Fixes) >= minFixShare*float64(s.Edits) {
		s.Factor += fixTerm * float64(s.Fixes) / float64(s.Edits)
		s.Notes = append(s.Notes, fmt.Sprintf("%d of its %s were fixes", s.Fixes, plural(s.Edits, "edit")))
	}
	if !s.Known {
		return
	}
	switch {
	case s.FirstEdit && firstEdits:
		s.Factor += firstEditTerm
		s.Notes = append(s.Notes, "first edit here by "+who)
	case s.FirstEdit:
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

// missingNote says which symbols usually changed with this one and did not
// now: "usually changes with web.focusJSON (4 of its 5 edits), untouched
// here", or "" when there is none.
func (s *SymbolHistory) missingNote() string {
	if len(s.Missing) == 0 {
		return ""
	}
	var names []string
	for _, m := range s.Missing {
		names = append(names, fmt.Sprintf("%s (%d of its %s)", m.Name, m.Together, plural(m.Edits, "edit")))
	}
	return "usually changes with " + strings.Join(names, ", ") + ", untouched here"
}

// judge sets the factor and the notes of every history that was asked
// for, once all were. A first edit counts only if it tells the review's
// items apart: if the authors edited some of the symbols before and not
// others. When every one is their first edit, judge returns what the
// review says of that once, in place of each item (see
// Review.HistoryNote), and why when it can: an author who wrote none of
// the commits the history holds up to the merge base is new to every
// symbol there is. Otherwise it returns "".
func (p *past) judge() string {
	if p == nil {
		return ""
	}
	first, edited := 0, 0
	for _, s := range p.seen {
		switch {
		case s.Known && s.FirstEdit:
			first++
		case s.Known:
			edited++
		}
	}
	for _, s := range p.seen {
		s.judge(len(p.authors), first > 0 && edited > 0)
		if note := s.missingNote(); note != "" {
			s.Factor += missingTerm
			s.Notes = append(s.Notes, note)
		}
	}
	if first == 0 || edited > 0 {
		return ""
	}
	who := "the merge request's author"
	if len(p.authors) > 1 {
		who += "s"
	}
	const once = ": every edit is a first edit, so that is not noted on each item and ranks none"
	for i := 0; i <= p.cutoff; i++ {
		if slices.Contains(p.authors, p.h.AuthorAt(i)) {
			return who + " edited none of these symbols before" + once
		}
	}
	return who + " wrote none of the indexed commits before it, which follow first parents" + once
}

// past reads the indexed history as it was at the merge base of a review.
type past struct {
	h      *lineage.History
	cutoff int       // position of the last revision at or before the merge base
	when   time.Time // the merge request was written: its latest commit

	authors []string         // of the merge request
	active  map[string]bool  // who committed in the AwayAfter up to when, past the merge base
	model   *knowledge.Model // fed the events up to cutoff of the symbols asked for
	before  map[place]string // the key of the symbol declared at a place at the merge base
	then    map[locator]*lineage.Symbol
	seen    map[lineage.ID]*SymbolHistory

	changes []ast.Change            // everything the merge request changed
	touched map[lineage.ID]bool     // the symbols among them, set with edited
	edited  map[string][]lineage.ID // the symbols each revision up to cutoff edited
}

// locator is where a symbol is in one revision: its file and key.
type locator struct{ path, key string }

// place is where a symbol is declared in one tree.
type place struct {
	path string
	line int
}

// newPast returns the history h as it was before the merge request rv, or
// nil when h is nil, empty or holds nothing at or before the merge base.
func newPast(ctx context.Context, repo *git.Repo, h *lineage.History, rv *Review, in semdiff.Input, ch *changed) (*past, error) {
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
	// The history may end at the merge base, long before the merge request
	// was written. Who has left is judged as of then all the same, from the
	// commits since on the target as well as the history's.
	since, err := repo.Authors(ctx, git.Options{Branch: rv.MergeBase + ".." + rv.Target})
	if err != nil {
		return nil, err
	}
	p := &past{
		h: h, cutoff: last, model: knowledge.New(h),
		before:  places(semdiff.TreeBefore(in.Tree, in.Files)),
		active:  map[string]bool{},
		seen:    map[lineage.ID]*SymbolHistory{},
		changes: ch.all,
	}
	_, p.when = h.RevisionAt(last)
	for _, a := range authors {
		p.authors = append(p.authors, a.Name)
		if a.Last.After(p.when) {
			p.when = a.Last
		}
	}
	for _, a := range append(since, authors...) {
		for _, t := range a.Times {
			if !t.After(p.when) && p.when.Sub(t) <= knowledge.AwayAfter {
				p.active[a.Name] = true
			}
		}
	}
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
// code, for a symbol the history does not know, and without a history. Its
// factor and notes are set by judge, once every symbol was asked for.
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
	s.Missing = p.missing(sym, events)
	p.seen[sym.ID] = s
	return s
}

// missing returns the symbols that usually changed in the same revisions
// as sym, of which events are those up to the merge base, and that the
// merge request does not touch: see CoChange.
func (p *past) missing(sym *lineage.Symbol, events []lineage.Event) []CoChange {
	p.index()
	_, last := p.h.RevisionAt(p.cutoff)
	since := last.Add(-couplingWindow)
	edits, together := 0, map[lineage.ID]int{}
	for _, e := range events {
		ids := p.edited[e.SHA]
		if e.Old == nil || e.New == nil || e.Time.Before(since) || len(ids) > maxCommitSymbols {
			continue
		}
		edits++
		for _, id := range ids {
			if id != sym.ID {
				together[id]++
			}
		}
	}
	var out []CoChange
	for id, n := range together {
		if n < minTogether || float64(n) < minTogetherShare*float64(edits) || p.touched[id] {
			continue
		}
		if s := p.asOf(id); s != nil {
			out = append(out, CoChange{Name: s.Package + "." + s.QualifiedName(), Path: s.Path, Line: s.StartLine, Together: n, Edits: edits})
		}
	}
	slices.SortFunc(out, func(a, b CoChange) int {
		return cmp.Or(cmp.Compare(b.Together, a.Together), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
	})
	return out[:min(len(out), maxMissing)]
}

// index lists, once, the symbols each revision up to the cutoff edited,
// leaving out those it added or deleted, and the symbols the merge request
// touches.
func (p *past) index() {
	if p.edited != nil {
		return
	}
	p.edited, p.touched = map[string][]lineage.ID{}, map[lineage.ID]bool{}
	for sym := range p.h.All() {
		for _, e := range p.upTo(sym.Events) {
			if e.Old != nil && e.New != nil {
				p.edited[e.SHA] = append(p.edited[e.SHA], sym.ID)
			}
		}
	}
	for _, c := range p.changes {
		if c.Old == nil {
			continue
		}
		if sym := p.at(locator{c.Old.Path, c.Old.Key}); sym != nil {
			p.touched[sym.ID] = true
		}
	}
}

// asOf returns the declaration of symbol id at the merge base, or nil when
// it did not exist there.
func (p *past) asOf(id lineage.ID) *ast.Symbol {
	events := p.upTo(p.h.Symbol(id).Events)
	if len(events) == 0 {
		return nil
	}
	return events[len(events)-1].New
}

// find returns the history's symbol for the one c edits, with its events
// up to the merge base, or nil when the history has none. The symbol is
// looked for where the merge base has it, among the symbols as they were
// there: the history's later revisions, of the target or of the merge
// request, may have moved, deleted or replaced it.
func (p *past) find(c semdiff.Change) (*lineage.Symbol, []lineage.Event) {
	key, ok := p.before[place{c.OldPath, c.OldLine}]
	if !ok {
		return nil, nil
	}
	sym := p.at(locator{c.OldPath, key})
	if sym == nil {
		return nil, nil
	}
	return sym, p.upTo(sym.Events)
}

// at returns the history's symbol that was at l at the merge base, or nil.
func (p *past) at(l locator) *lineage.Symbol {
	if p.then == nil {
		p.then = map[locator]*lineage.Symbol{}
		for sym := range p.h.All() {
			if events := p.upTo(sym.Events); len(events) > 0 {
				if s := events[len(events)-1].New; s != nil {
					p.then[locator{s.Path, s.Key}] = sym
				}
			}
		}
	}
	return p.then[l]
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
// request's authors, the share of those who had left when it was written
// (who had not committed for knowledge.AwayAfter, here or on the target),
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
		case p.model.Departed(w.Author, p.when) && !p.active[p.model.Authors()[w.Author]]:
			s.Departed += w.W / total
		}
	}
}
