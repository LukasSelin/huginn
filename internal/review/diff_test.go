package review

import (
	"context"
	"slices"
	"strings"
	"testing"

	"huginn/internal/git"
	"huginn/internal/gittest"
)

// reviewOf reviews the change from before to after, each the files of one
// commit, showing at most lines lines of diff.
func reviewOf(t *testing.T, before, after map[string]string, lines int) *Review {
	t.Helper()
	r := gittest.New(t)
	before["go.mod"] = "module example.com/shop\n"
	r.Commit("before", before)
	r.Git("checkout", "-q", "-b", "feature")
	r.Commit("after", after)
	repo, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rv, err := Build(context.Background(), repo, Options{DiffLines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return rv
}

// focusOn returns the focus item named name.
func focusOn(t *testing.T, rv *Review, name string) Focus {
	t.Helper()
	i := slices.IndexFunc(rv.Focus, func(f Focus) bool { return f.Name == name })
	if i < 0 {
		t.Fatalf("no focus on %s in %+v", name, rv.Focus)
	}
	return rv.Focus[i]
}

// written writes a diff as the tests compare it: every hunk after the
// lines enclosing it, "*" before the hunks to read first.
func written(d *Diff) string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	for _, h := range d.Hunks {
		if h.First {
			b.WriteString("*")
		}
		b.WriteString("@ " + strings.Join(h.Within, " › ") + "\n")
		for _, l := range h.Lines {
			b.WriteString(l.Op + l.Text + "\n")
		}
	}
	return b.String()
}

func TestDiff(t *testing.T) {
	const body = "\ttotal := 0\n\tfor _, n := range ns {\n\t\ttotal += n\n\t}\n\treturn total\n}\n"
	for _, tc := range []struct {
		name          string
		before, after map[string]string
		focus, want   string
	}{
		{
			"a function moved and renamed shows the lines edited on the way",
			map[string]string{"a/a.go": "package a\n\nfunc Sum(ns []int) int {\n" + body, "b/b.go": "package b\n"},
			map[string]string{"a/a.go": "package a\n", "b/b.go": "package b\n\nfunc Sum(ns []int) int {\n" + strings.Replace(body, "total += n", "total += 2 * n", 1)},
			"b.Sum",
			"*@ func Sum(ns []int) int\n total := 0\n for _, n := range ns {\n-\ttotal += n\n+\ttotal += 2 * n\n }\n return total\n",
		},
		{
			"lines indented anew under a guard are not changed",
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tn++\n\tn *= 2\n\tn--\n\treturn n\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tif n > 0 {\n\t\tn++\n\t\tn *= 2\n\t\tn--\n\t}\n\treturn n\n}\n"},
			"a.F",
			"*@ \n func F(n int) int {\n+\tif n > 0 {\n \t\tn++\n \t\tn *= 2\n \t\tn--\n+\t}\n \treturn n\n }\n",
		},
		{
			"fields aligned anew are not changed",
			map[string]string{"a/a.go": "package a\n\ntype T struct {\n\tA int\n\tB int\n\tC int\n\tD int\n}\n"},
			map[string]string{"a/a.go": "package a\n\ntype T struct {\n\tA      int\n\tB      int\n\tC      int\n\tD      int\n\tLonger int\n}\n"},
			"a.T",
			"*@ type T struct\n \tC      int\n \tD      int\n+\tLonger int\n }\n",
		},
		{
			"spaces in a string are",
			map[string]string{"a/a.go": "package a\n\nfunc F() string {\n\treturn \"a b\"\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F() string {\n\treturn \"a  b\"\n}\n"},
			"a.F",
			"*@ \n func F() string {\n-\treturn \"a b\"\n+\treturn \"a  b\"\n }\n",
		},
		{
			"spaces starting a line of a string are, when nothing else is",
			map[string]string{"a/a.go": "package a\n\nfunc F() string {\n\treturn `a\nb`\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F() string {\n\treturn `a\n\tb`\n}\n"},
			"a.F",
			"*@ \n func F() string {\n \treturn `a\n-b`\n+\tb`\n }\n",
		},
		{
			"code extracted is said to have moved",
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tif n > 9 {\n\t\tn = 9\n\t}\n\tif n < 0 {\n\t\tn = 0\n\t}\n\treturn n * 2\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\treturn clamp(n) * 2\n}\n\nfunc clamp(n int) int {\n\tif n > 9 {\n\t\tn = 9\n\t}\n\tif n < 0 {\n\t\tn = 0\n\t}\n\treturn n\n}\n"},
			"a.F",
			"*@ \n func F(n int) int {\n>\t… 6 lines now in clamp\n-\treturn n * 2\n+\treturn clamp(n) * 2\n }\n",
		},
		{
			"lines removed are not said to have moved because an added function has the same ones here and there",
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tif n > 9 {\n\t\treturn 9\n\t}\n\tn++\n\treturn n\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\treturn n\n}\n\nfunc other(n int) int {\n\tn++\n\tfor n > 3 {\n\t\tn--\n\t}\n\tif n > 9 {\n\t\tprintln(n)\n\t\treturn 9\n\t}\n\treturn n\n}\n"},
			"a.F",
			"*@ \n func F(n int) int {\n-\tif n > 9 {\n-\t\treturn 9\n-\t}\n-\tn++\n \treturn n\n }\n",
		},
		{
			"code extracted far from the call to it is said to have moved",
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tn += 1\n\tn += 2\n\tn += 3\n\tn += 4\n\tn += 5\n\tn += 6\n\tn += 7\n\tn -= 1\n\tn -= 2\n\tn -= 3\n\treturn n\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) int {\n\tn = less(n)\n\tn += 1\n\tn += 2\n\tn += 3\n\tn += 4\n\tn += 5\n\tn += 6\n\tn += 7\n\treturn n\n}\n\nfunc less(n int) int {\n\tn -= 1\n\tn -= 2\n\tn -= 3\n\treturn n\n}\n"},
			"a.F",
			"*@ \n func F(n int) int {\n+\tn = less(n)\n \tn += 1\n \tn += 2\n*@ func F(n int) int\n \tn += 6\n \tn += 7\n>\t… 3 lines now in less\n \treturn n\n }\n",
		},
		{
			"spaces starting a line of a string are, when other lines are too",
			map[string]string{"a/a.go": "package a\n\nfunc F() string {\n\tn := 1\n\t_ = n\n\treturn `a:\nb: 1`\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F() string {\n\tn := 2\n\t_ = n\n\treturn `a:\n  b: 1`\n}\n"},
			"a.F",
			"*@ \n func F() string {\n-\tn := 1\n+\tn := 2\n \t_ = n\n \treturn `a:\n-b: 1`\n+  b: 1`\n }\n",
		},
		{
			"a hunk is placed by what encloses it, not by the block closed above it",
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) (m int) {\n\tm++\n\tswitch n {\n\tcase 1:\n\t\tif m > 0 {\n\t\t\tm = 1\n\t\t\tm = 2\n\t\t\tm = 3\n\t\t}\n\t\tm = 4\n\t\tm = 5\n\t}\n\treturn m\n}\n"},
			map[string]string{"a/a.go": "package a\n\nfunc F(n int) (m int) {\n\tm++\n\tswitch n {\n\tcase 1:\n\t\tif m > 0 {\n\t\t\tm = 1\n\t\t\tm = 2\n\t\t\tm = 3\n\t\t}\n\t\tm = 44\n\t\tm = 5\n\t}\n\treturn m\n}\n"},
			"a.F",
			"*@ func F(n int) (m int) › switch n › case 1:\n \t\tm = 3\n \t}\n-\tm = 4\n+\tm = 44\n \tm = 5\n }\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := written(focusOn(t, reviewOf(t, tc.before, tc.after, 0), tc.focus).Diff)
			if got != tc.want {
				t.Errorf("diff:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}
