package ast

import (
	goast "go/ast"
	"go/parser"
	"go/token"
)

// DeclRefs is what a declaration refers to outside of a function body.
type DeclRefs struct {
	Refs      []Ref
	FieldRefs []FieldRef // in the initializers of vars and consts
}

// OutsideBodies returns what each declaration in src refers to in what
// Symbol.Refs leaves out: the receiver, type parameters, parameters and
// results of a function or method, the definition of a type, and the type
// and initializer of a var or const. They are given by the Key the symbol
// has in ParseSource's File; symbols do not carry them.
//
// Names are resolved as in a function body, without type checking. A file
// with syntax errors gives the references that could be recovered.
func OutsideBodies(path string, src []byte) map[string]DeclRefs {
	fset := token.NewFileSet()
	f, _ := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if f == nil {
		return nil
	}
	imports := importNames(f)
	out := map[string]DeclRefs{}
	seen := map[string]int{}
	add := func(key string, collect func(*refCollector)) {
		r := newRefCollector(fset, imports)
		collect(r)
		var d DeclRefs
		d.Refs, d.FieldRefs = r.sorted()
		out[uniqueKey(seen, key)] = d
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *goast.FuncDecl:
			key := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				base, _ := recvBase(d.Recv.List[0].Type)
				key = base + "." + key
			}
			add(key, func(r *refCollector) { r.signature(d) })
		case *goast.GenDecl:
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *goast.TypeSpec:
					add(sp.Name.Name, func(r *refCollector) { r.definition(sp) })
				case *goast.ValueSpec:
					for i, name := range sp.Names {
						add(name.Name, func(r *refCollector) { r.value(sp, i) })
					}
				}
			}
		}
	}
	return out
}

// signature records what the header of d refers to. The names of its
// parameters hide nothing there, only its type parameters do.
func (r *refCollector) signature(d *goast.FuncDecl) {
	if d.Recv != nil {
		for _, f := range d.Recv.List {
			r.declareTypeArgs(f.Type)
		}
	}
	r.declareFields(d.Type.TypeParams)
	r.fieldTypes(d.Recv, d.Type.TypeParams, d.Type.Params, d.Type.Results)
}

// declareTypeArgs records the type parameters that a receiver of type e
// names, the T of *Set[T], as declared.
func (r *refCollector) declareTypeArgs(e goast.Expr) {
	for {
		switch x := e.(type) {
		case *goast.StarExpr:
			e = x.X
		case *goast.ParenExpr:
			e = x.X
		case *goast.IndexExpr:
			r.declareIdents(x.Index)
			return
		case *goast.IndexListExpr:
			r.declareIdents(x.Indices...)
			return
		default:
			return
		}
	}
}

// definition records what the definition of a type refers to.
func (r *refCollector) definition(sp *goast.TypeSpec) {
	r.declareFields(sp.TypeParams)
	r.fieldTypes(sp.TypeParams)
	r.typeExpr(sp.Type)
}

// value records what the type and the initializer of the i-th name of sp
// refer to.
func (r *refCollector) value(sp *goast.ValueSpec, i int) {
	if sp.Type != nil {
		r.typeExpr(sp.Type)
	}
	if len(sp.Values) == 1 {
		i = 0 // var a, b = f()
	}
	if i < len(sp.Values) {
		goast.Inspect(sp.Values[i], r.declare)
		goast.Inspect(sp.Values[i], r.visit)
	}
}

// fieldTypes records what the types in the lists refer to.
func (r *refCollector) fieldTypes(lists ...*goast.FieldList) {
	for _, fl := range lists {
		if fl == nil {
			continue
		}
		for _, f := range fl.List {
			r.typeExpr(f.Type)
		}
	}
}

// typeExpr records what the type e refers to. The names of fields, methods
// and parameters inside it are not references.
func (r *refCollector) typeExpr(e goast.Expr) {
	goast.Inspect(e, func(n goast.Node) bool {
		switch x := n.(type) {
		case *goast.FuncType:
			r.skipFieldNames(x.Params)
			r.skipFieldNames(x.Results)
		case *goast.StructType:
			r.skipFieldNames(x.Fields)
		case *goast.InterfaceType:
			r.skipFieldNames(x.Methods)
		}
		return true
	})
	goast.Inspect(e, r.visit)
}
