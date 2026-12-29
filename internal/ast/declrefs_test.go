package ast

import (
	"slices"
	"testing"
)

func TestOutsideBodies(t *testing.T) {
	src := []byte(`package p

import "example.com/m/store"

func (s *Set[T]) Add(v T, Config Config, f func(name Arg) Res) store.Err { return hidden() }

func Map[K comparable, V Limit](m map[K]V) [Size]V { panic(0) }

type Set[T Elem] struct {
	Items []T
	store.Base
	next *Set[T]
}

type Doer interface {
	Do(arg In) (out Out)
	Other
}

var a, b = Make(store.Options{Path: Default})

var _ Doer = nil
var _ Other = nil

const Size Int = Two * 2

func init() {}
func init() {}
`)
	got := OutsideBodies("p.go", src)
	for key, want := range map[string][]string{
		"Set.Add": {"Arg", "Config", "Res", "Set", "store.Err"},
		"Map":     {"Limit", "Size", "comparable"},
		"Set":     {"Elem", "Set", "store.Base"},
		"Doer":    {"In", "Other", "Out"},
		"a":       {"Default", "Make", "store.Options"},
		"b":       {"Default", "Make", "store.Options"},
		"_":       {"Doer", "nil"},
		"_#2":     {"Other", "nil"},
		"Size":    {"Int", "Two"},
		"init":    nil,
		"init#2":  nil,
	} {
		var names []string
		for _, r := range got[key].Refs {
			name := r.Name
			if r.Kind == RefImport {
				name = "store." + name
			}
			names = append(names, name)
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Errorf("%s refers to %q, want %q", key, names, want)
		}
	}
	if fs := got["a"].FieldRefs; len(fs) != 1 || fs[0].Type != "Options" || fs[0].Name != "Path" {
		t.Errorf("a uses fields %+v, want store.Options.Path", fs)
	}

	// The keys are those of the symbols.
	f, err := ParseSource("p.go", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range f.Symbols {
		if _, ok := got[s.Key]; !ok {
			t.Errorf("no entry for %s", s.Key)
		}
	}
	if len(got) != len(f.Symbols) {
		t.Errorf("%d entries for %d symbols", len(got), len(f.Symbols))
	}
}
