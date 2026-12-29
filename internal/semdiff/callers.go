package semdiff

import (
	"slices"
	"strings"

	"huginn/internal/ast"
)

// site is one declaration's references to one target.
type site struct {
	caller *ast.Symbol
	file   *ast.File
	pkg    string // the caller's package import path
	uses   int
	approx bool
}

type callerID struct{ pkg, path, key string }

// index maps the symbols of a tree to the declarations that refer to them.
type index struct {
	exact    map[string][]site // by symbol id, see symID
	byMethod map[string][]site // calls x.Name() with unknown x, by Name
	imports  map[*ast.File]map[string]bool

	fields      map[string][]site // field uses by symID of "Type.Field"
	fieldByName map[string][]site // field uses x.Name with unknown x, by Name

	types       []typeSite             // type declarations, for implementer search
	methodSets  map[string]methodSet   // methods by symID of the receiver base type
	methodFiles map[string][]*ast.File // files declaring them, by the same id

	outside func(path string) bool // whether a file is outside Input.Scope; nil without one
}

// isOutside reports whether the file at path is outside Input.Scope.
func (idx *index) isOutside(path string) bool { return idx.outside != nil && idx.outside(path) }

// symID identifies a symbol across a tree: its package import path and its
// key without the "#n" suffix for repeated names.
func symID(pkg, key string) string {
	key, _, _ = strings.Cut(key, "#")
	return pkg + "\x00" + key
}

func newIndex(tree []*ast.File, pkgOf func(path, pkg string) string) *index {
	idx := &index{
		exact:    map[string][]site{},
		byMethod: map[string][]site{},
		imports:  map[*ast.File]map[string]bool{},

		fields:      map[string][]site{},
		fieldByName: map[string][]site{},

		methodSets:  map[string]methodSet{},
		methodFiles: map[string][]*ast.File{},
	}
	methods := map[string]bool{}
	for _, f := range tree {
		idx.addDecls(f, pkgOf(f.Path, f.Package), methods)
	}
	for _, f := range tree {
		idx.addRefs(f, pkgOf(f.Path, f.Package), methods)
	}
	return idx
}

// addDecls indexes the method sets and type declarations of f, a file of
// package pkg, and adds the symIDs of its methods to methods.
func (idx *index) addDecls(f *ast.File, pkg string, methods map[string]bool) {
	for _, s := range f.Symbols {
		switch s.Kind {
		case ast.KindMethod:
			methods[symID(pkg, s.Key)] = true
			id := symID(pkg, s.Recv)
			if idx.methodSets[id] == nil {
				idx.methodSets[id] = methodSet{}
			}
			idx.methodSets[id][s.Name] = unqualified(s.MethodKey())
			if fs := idx.methodFiles[id]; len(fs) == 0 || fs[len(fs)-1] != f {
				idx.methodFiles[id] = append(fs, f)
			}
		case ast.KindType:
			idx.types = append(idx.types, typeSite{sym: s, file: f, pkg: pkg})
		case ast.KindFunc, ast.KindVar, ast.KindConst:
			// Only methods and types make up method sets.
		}
	}
}

// addRefs indexes the imports of f, a file of package pkg, and the
// references its declarations make. methods holds the symIDs of every
// method in the tree.
func (idx *index) addRefs(f *ast.File, pkg string, methods map[string]bool) {
	ims := map[string]bool{}
	for _, im := range f.Imports {
		ims[im.Path] = true
	}
	idx.imports[f] = ims

	for _, s := range f.Symbols {
		for _, ref := range s.Refs {
			idx.addRef(site{caller: s, file: f, pkg: pkg, uses: ref.Count}, ref, methods)
		}
		for _, ref := range s.FieldRefs {
			idx.addFieldRef(site{caller: s, file: f, pkg: pkg, uses: ref.Count}, ref)
		}
	}
}

// addRef indexes ref, made at st.
func (idx *index) addRef(st site, ref ast.Ref, methods map[string]bool) {
	switch ref.Kind {
	case ast.RefLocal:
		id := symID(st.pkg, ref.Name)
		idx.exact[id] = append(idx.exact[id], st)
	case ast.RefImport:
		id := symID(ref.Pkg, ref.Name)
		idx.exact[id] = append(idx.exact[id], st)
	case ast.RefMethod:
		// A call on the receiver resolves to the receiver's own method when
		// it has one; otherwise it may be promoted from an embedded field or
		// be a func-typed field, and only the name is known.
		if id := symID(st.pkg, ref.Recv+"."+ref.Name); ref.Recv != "" && methods[id] {
			idx.exact[id] = append(idx.exact[id], st)
			return
		}
		st.approx = true
		idx.byMethod[ref.Name] = append(idx.byMethod[ref.Name], st)
	}
}

// addFieldRef indexes the field use ref, made at st.
func (idx *index) addFieldRef(st site, ref ast.FieldRef) {
	switch {
	case ref.Approximate():
		st.approx = true
		idx.fieldByName[ref.Name] = append(idx.fieldByName[ref.Name], st)
	case ref.Pkg != "":
		id := symID(ref.Pkg, ref.Type+"."+ref.Name)
		idx.fields[id] = append(idx.fields[id], st)
	default:
		id := symID(st.pkg, ref.Type+"."+ref.Name)
		idx.fields[id] = append(idx.fields[id], st)
	}
}

// callers returns the declarations referring to s, which lives in package
// pkg, and whether any were matched approximately. record, if not nil, is
// called for each caller.
//
// A method call whose receiver type is unknown is matched by name, and only
// from code that can plausibly hold a value of the method's type: the
// method's own package and the files that import it.
func (idx *index) callers(s *ast.Symbol, pkg string, record func(callerID, Caller)) ([]Caller, bool) {
	byCaller := map[callerID]*Caller{}
	var order []callerID
	for _, st := range idx.sites(s, pkg) {
		id := callerID{st.pkg, st.file.Path, st.caller.Key}
		c := byCaller[id]
		if c == nil {
			c = &Caller{
				Package: st.pkg,
				Name:    qualified(st.caller),
				Path:    st.file.Path,
				Line:    st.caller.StartLine,
				Test:    strings.HasSuffix(st.file.Path, "_test.go"),
				Outside: idx.isOutside(st.file.Path),
			}
			byCaller[id] = c
			order = append(order, id)
		}
		c.Calls += st.uses
		c.Approximate = c.Approximate || st.approx
	}

	out := make([]Caller, 0, len(order))
	approx := false
	for _, id := range order {
		c := *byCaller[id]
		out = append(out, c)
		approx = approx || c.Approximate
		if record != nil {
			record(id, c)
		}
	}
	sortCallers(out)
	return out, approx
}

// sites returns the references to s, which lives in package pkg, leaving
// out its references to itself.
func (idx *index) sites(s *ast.Symbol, pkg string) []site {
	sites := idx.exact[symID(pkg, s.Key)]
	if s.Kind == ast.KindMethod {
		importable := strings.TrimSuffix(pkg, "_test")
		for _, st := range idx.byMethod[s.Name] {
			if st.pkg == pkg || idx.imports[st.file][importable] {
				sites = append(sites, st)
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(sites), func(st site) bool {
		return st.pkg == pkg && st.caller.Key == s.Key // recursion
	})
}

// Index resolves the references between the declarations of one tree, as
// the callers in a Report are resolved.
type Index struct{ idx *index }

// NewIndex indexes tree. pkgOf returns the import path of the package
// declared as pkg in the file at path.
func NewIndex(tree []*ast.File, pkgOf func(path, pkg string) string) *Index {
	return &Index{newIndex(tree, pkgOf)}
}

// Use is one declaration's references to a symbol.
type Use struct {
	Caller      *ast.Symbol // as it appears in the indexed tree
	Package     string      // the caller's import path
	Calls       int         // occurrences
	Approximate bool        // some were matched by method name only
}

// Uses returns the declarations referring to s, which lives in package pkg,
// each once.
func (x *Index) Uses(s *ast.Symbol, pkg string) []Use { return uses(x.idx.sites(s, pkg)) }

// ValueUses returns the declarations using method s, which lives in package
// pkg, as a value without calling it, f := x.Name, each once. On the
// receiver of a method of the same type the use is exact; elsewhere only
// the name is known, so, like a method call, it is matched by name in pkg
// and in the files that import it, and may be a field of that name. It
// returns nil for anything but a method.
func (x *Index) ValueUses(s *ast.Symbol, pkg string) []Use {
	if s.Kind != ast.KindMethod {
		return nil
	}
	idx := x.idx
	sites := slices.Clone(idx.fields[symID(pkg, s.Recv+"."+s.Name)])
	importable := strings.TrimSuffix(pkg, "_test")
	for _, st := range idx.fieldByName[s.Name] {
		if st.pkg == pkg || idx.imports[st.file][importable] {
			sites = append(sites, st)
		}
	}
	return uses(slices.DeleteFunc(sites, func(st site) bool {
		return st.pkg == pkg && st.caller.Key == s.Key
	}))
}

// FieldUses returns the declarations using field name of struct type typ,
// declared in package pkg, each once. Where the struct's type is not known,
// the field is matched by name in pkg and in the files that import it.
func (x *Index) FieldUses(typ, name, pkg string) []Use {
	return uses(x.idx.fieldSites(typ, name, pkg))
}

// uses folds sites into one Use per caller, in order of first appearance.
func uses(sites []site) []Use {
	at := map[*ast.Symbol]int{}
	var out []Use
	for _, st := range sites {
		i, ok := at[st.caller]
		if !ok {
			i = len(out)
			at[st.caller] = i
			out = append(out, Use{Caller: st.caller, Package: st.pkg})
		}
		out[i].Calls += st.uses
		out[i].Approximate = out[i].Approximate || st.approx
	}
	return out
}

// unkeyedLiterals counts the unkeyed literals T{1, "x"} of type typ,
// declared in package pkg. Their type is spelled out, so the count is exact
// as far as names go.
func (idx *index) unkeyedLiterals(typ, pkg string) (n int) {
	for _, st := range idx.fields[symID(pkg, typ+".")] {
		n += st.uses
	}
	return n
}

// fieldUses counts the uses of field name of struct type typ, declared in
// package pkg, and reports whether some were matched by field name only.
// Like method calls, such uses are only searched in pkg itself and in the
// files that import it.
func (idx *index) fieldUses(typ, name, pkg string) (uses int, approx bool) {
	for _, st := range idx.fieldSites(typ, name, pkg) {
		uses += st.uses
		approx = approx || st.approx
	}
	return uses, approx
}

// fieldSites returns the uses fieldUses counts.
func (idx *index) fieldSites(typ, name, pkg string) []site {
	sites := slices.Clone(idx.fields[symID(pkg, typ+"."+name)])
	importable := strings.TrimSuffix(pkg, "_test")
	for _, st := range idx.fieldByName[name] {
		if st.pkg == pkg || idx.imports[st.file][importable] {
			sites = append(sites, st)
		}
	}
	return sites
}
