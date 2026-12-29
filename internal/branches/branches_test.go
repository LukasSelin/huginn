package branches

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"huginn/internal/git"
	"huginn/internal/gittest"
)

const (
	storeSrc = `package store

type Config struct {
	Path string
	Size int
}

func Open(path string) error { return nil }

func Load(id int) int { return id }

type DB struct{ n int }

func (d *DB) Close() error { return nil }
`
	apiSrc = `package api

import "example.com/m/store"

func Serve() { store.Open("x") }

func Other() int { return 1 }
`
)

// newRepo makes a repository with packages store and api on master.
func newRepo(t *testing.T) *gittest.Repo {
	r := gittest.New(t)
	r.Commit("root", map[string]string{
		"go.mod":         "module example.com/m\n",
		"store/store.go": storeSrc,
		"api/api.go":     apiSrc,
	})
	return r
}

// branch commits files on a new branch off from.
func branch(r *gittest.Repo, name, from string, files map[string]string) {
	r.Git("checkout", "-q", "-b", name, from)
	r.Commit(name, files)
}

// edit replaces old with new in src, which must have it once.
func edit(t *testing.T, src, old, repl string) string {
	t.Helper()
	if strings.Count(src, old) != 1 {
		t.Fatalf("%q is not in the source once", old)
	}
	return strings.Replace(src, old, repl, 1)
}

func compare(t *testing.T, r *gittest.Repo, opts Options) *Report {
	t.Helper()
	repo, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Base == "" {
		opts.Base = "master"
	}
	rep, err := Compare(context.Background(), repo, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// describe writes the pairs as short lines, sorted.
func describe(rep *Report) []string {
	var out []string
	for _, p := range rep.Pairs {
		ab := []string{p.A, p.B}
		if p.Relation != Stacked {
			slices.Sort(ab)
		}
		pair := strings.Join(ab, " ")
		if len(p.Overlaps)+len(p.Risks) == 0 {
			out = append(out, pair+": "+p.Relation.String())
		}
		for _, o := range p.Overlaps {
			out = append(out, fmt.Sprintf("%s: %s %s duplicate=%t", pair, p.Relation, o.A.Name, o.Duplicate))
		}
		for _, k := range p.Risks {
			for _, u := range k.Uses {
				out = append(out, fmt.Sprintf("%s: %s %s %s %s breaking=%t used by %s approx=%t",
					pair, p.Relation, k.Changer, k.Change, k.Name, k.Breaking, u.Name, u.Approximate))
			}
		}
	}
	slices.Sort(out)
	return out
}

func check(t *testing.T, rep *Report, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := describe(rep); !slices.Equal(got, want) {
		t.Errorf("pairs =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestBreaks(t *testing.T) {
	for _, tt := range []struct {
		name     string
		old, new string // in store.go, on branch a
		body     string // of api.Other, on branch b
		want     string
	}{
		{"signature", "Load(id int)", "Load(id, n int)", "return store.Load(1)",
			"a b: risk a changes the signature of store.Load breaking=true used by api.Other approx=false"},
		{"deleted", "func Load(id int) int { return id }\n", "", "return store.Load(1)",
			"a b: risk a deletes store.Load breaking=true used by api.Other approx=false"},
		{"body", "return id", "return id + 1", "return store.Load(1)",
			"a b: risk a edits store.Load breaking=false used by api.Other approx=false"},
		{"method", "Close() error", "Close(force bool) error", "var d store.DB; d.Close(); return 1",
			"a b: risk a changes the signature of store.(*DB).Close breaking=true used by api.Other approx=true"},
		{"field", "\tSize int\n", "", "c := store.Config{Size: 2}; return len(c.Path)",
			"a b: risk a removes field store.Config.Size breaking=true used by api.Other approx=false"},
		{"unused field", "\tSize int\n", "", "c := store.Config{Path: \"p\"}; return len(c.Path)",
			"a b: independent"},
		{"unrelated", "return id", "return id + 1", "return 2", "a b: independent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepo(t)
			branch(r, "a", "master", map[string]string{"store/store.go": edit(t, storeSrc, tt.old, tt.new)})
			branch(r, "b", "master", map[string]string{"api/api.go": edit(t, apiSrc, "return 1", tt.body)})
			check(t, compare(t, r, Options{}), tt.want)
		})
	}
}

func TestBreaksOutsideBodies(t *testing.T) {
	const deletes = "a b: risk a deletes store.Config breaking=true used by api.%s approx=false"
	noConfig := edit(t, storeSrc, "type Config struct {\n\tPath string\n\tSize int\n}\n", "")
	for _, tt := range []struct{ name, decl, want string }{
		{"parameter", "func New(c *store.Config) {}", fmt.Sprintf(deletes, "New")},
		{"result", "func New() []store.Config { return nil }", fmt.Sprintf(deletes, "New")},
		{"field", "type New struct{ c store.Config }", fmt.Sprintf(deletes, "New")},
		{"embedded", "type New struct{ *store.Config }", fmt.Sprintf(deletes, "New")},
		{"interface", "type New interface{ Do(store.Config) }", fmt.Sprintf(deletes, "New")},
		{"var type", "var New map[string]store.Config", fmt.Sprintf(deletes, "New")},
		{"initializer", "var New = func() any { return store.Config{} }", fmt.Sprintf(deletes, "New")},
		{"other package's name", "func New(Config int) {}", "a b: independent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepo(t)
			branch(r, "a", "master", map[string]string{"store/store.go": noConfig})
			branch(r, "b", "master", map[string]string{"api/api.go": apiSrc + "\n" + tt.decl + "\n"})
			check(t, compare(t, r, Options{}), tt.want)
		})
	}
}

func TestImplementers(t *testing.T) {
	const (
		iface  = "package store\n\ntype Sink interface {\n\tPut(k string) error\n\tLen() int\n}\n"
		disk   = "package disk\n\nimport \"example.com/m/store\"\n\ntype Disk struct{}\n\nfunc (d *Disk) Put(k string) error { return nil }\n"
		length = "\nfunc (d *Disk) Len() int { return 0 }\n"
		flush  = "\nfunc (d *Disk) Flush() error { return nil }\n"
		file   = "disk/disk.go"
	)
	adds := "a b: risk a adds Flush to store.Sink breaking=true used by disk.Disk approx=true"
	add := edit(t, iface, "Len() int\n", "Len() int\n\tFlush() error\n")
	for _, tt := range []struct {
		name  string
		base  string // disk.go on master
		iface string // sink.go on branch a
		path  string // the file branch b writes
		src   string
		want  string
	}{
		{"new type", "", add, file, disk + length, adds},
		{"completed by a method", disk, add, "disk/len.go", "package disk\n" + length, adds},
		{"changed method", "", edit(t, iface, "k string", "k int"), file, disk + length,
			"a b: risk a changes the methods of store.Sink breaking=true used by disk.Disk approx=true"},
		{"removed method", "", edit(t, iface, "\tLen() int\n", ""), file, disk + length, "a b: independent"},
		{"has the new method", "", add, file, disk + length + flush, "a b: independent"},
		{"implements only a part", "", add, file, disk, "a b: independent"},
		{"implemented before", disk + length, add, "disk/more.go", "package disk\n\nfunc More() {}\n", "a b: independent"},
		{"renamed", disk + length, add, file, strings.ReplaceAll(disk+length, "Disk", "Drive"), "a b: independent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepo(t)
			files := map[string]string{"store/sink.go": iface}
			if tt.base != "" {
				files[file] = tt.base
			}
			r.Commit("sink", files)
			branch(r, "a", "master", map[string]string{"store/sink.go": tt.iface})
			branch(r, "b", "master", map[string]string{tt.path: tt.src})
			check(t, compare(t, r, Options{}), tt.want)
		})
	}
}

// A signature that named the type before the branch is no new reference.
func TestSignatureAlreadyReferred(t *testing.T) {
	src := apiSrc + "\nfunc Use(c store.Config) int { return 1 }\n"
	r := newRepo(t)
	r.Commit("use", map[string]string{"api/api.go": src})
	branch(r, "a", "master", map[string]string{"store/store.go": edit(t, storeSrc, "type Config struct", "type Settings struct")})
	branch(r, "b", "master", map[string]string{"api/api.go": edit(t, src, "c store.Config) int { return 1 }", "c store.Config, n int) int { return n }")})
	check(t, compare(t, r, Options{}), "a b: independent")
}

// A reference that was there before the branch is no news: whoever changed
// the symbol saw it and had to update it.
func TestBreaksOnlyNewReferences(t *testing.T) {
	r := newRepo(t)
	branch(r, "a", "master", map[string]string{"store/store.go": edit(t, storeSrc, "return nil }\n\nfunc Load", "panic(1) }\n\nfunc Load")})
	branch(r, "b", "master", map[string]string{"api/api.go": edit(t, apiSrc, `store.Open("x")`, `store.Open("y")`)})
	check(t, compare(t, r, Options{}), "a b: independent")
}

func TestOverlaps(t *testing.T) {
	r := newRepo(t)
	branch(r, "a", "master", map[string]string{
		"store/store.go": edit(t, storeSrc, "return id", "return id + 1"),
		"store/a.go":     "package store\n\nfunc New() int { return 1 }\n\nfunc init() {}\n",
	})
	branch(r, "b", "master", map[string]string{
		"store/store.go": edit(t, storeSrc, "return id", "return id + 2"),
		"store/b.go":     "package store\n\nfunc New() int { return 1 }\n\nfunc init() {}\n",
	})
	branch(r, "c", "master", map[string]string{"store/store.go": edit(t, storeSrc, "return id", "return id + 1")})
	check(t, compare(t, r, Options{}),
		"a b: conflict store.Load duplicate=false",
		"a b: conflict store.New duplicate=true",
		"b c: conflict store.Load duplicate=false",
		"a c: independent") // the same edit
	check(t, compare(t, r, Options{Names: []string{"c"}}),
		"b c: conflict store.Load duplicate=false",
		"a c: independent")
}

func TestStackedAndShared(t *testing.T) {
	r := newRepo(t)
	shared := edit(t, storeSrc, "return id", "return id + 1")
	branch(r, "low", "master", map[string]string{"store/store.go": shared})
	branch(r, "x", "low", map[string]string{"store/store.go": edit(t, shared, "return id + 1", "return id + 3")})
	branch(r, "y", "low", map[string]string{"api/api.go": edit(t, apiSrc, "return 1", "return 2")})
	check(t, compare(t, r, Options{}),
		"x low: stacked",
		"y low: stacked",
		"x y: independent") // y holds low's edit of Load, but did nothing to it
}

func TestLandedAndCopies(t *testing.T) {
	r := newRepo(t)
	next := edit(t, storeSrc, "return id", "return id + 1")
	branch(r, "squashed", "master", map[string]string{"store/store.go": next})
	branch(r, "open", "master", map[string]string{"api/api.go": edit(t, apiSrc, "return 1", "return 2")})
	r.Git("update-ref", "refs/remotes/origin/open", "open")
	r.Commit("more", map[string]string{"api/api.go": edit(t, apiSrc, "return 1", "return 3")})
	r.Git("update-ref", "refs/remotes/origin/squashed", "squashed")
	r.Git("checkout", "-q", "master")
	r.Commit("squash", map[string]string{"store/store.go": next})

	rep := compare(t, r, Options{})
	if len(rep.Landed) != 1 || !strings.HasSuffix(rep.Landed[0], "squashed") {
		t.Errorf("landed = %v, want squashed once", rep.Landed)
	}
	if !slices.Equal(rep.Branches, []string{"open"}) {
		t.Errorf("branches = %v, want open without its older remote copy", rep.Branches)
	}
}

func TestLimitAndUnknown(t *testing.T) {
	r := newRepo(t)
	for i, b := range []string{"old", "mid", "new"} {
		branch(r, b, "master", map[string]string{"api/api.go": edit(t, apiSrc, "return 1", fmt.Sprint("return ", i+5))})
	}
	rep := compare(t, r, Options{Limit: 2})
	if !slices.Equal(rep.Branches, []string{"new", "mid"}) || rep.Omitted != 1 {
		t.Errorf("branches = %v, %d omitted, want the two latest", rep.Branches, rep.Omitted)
	}
	rep = compare(t, r, Options{Limit: 2, Names: []string{"old"}})
	if !slices.Equal(rep.Branches, []string{"old", "new"}) {
		t.Errorf("branches = %v, want the named one kept", rep.Branches)
	}
	repo, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compare(context.Background(), repo, Options{Base: "master", Names: []string{"nope"}}); err == nil {
		t.Error("no error for an unknown branch")
	}
}
