package git

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"huginn/internal/gittest"
)

func TestPatch(t *testing.T) {
	r := gittest.New(t)
	r.Commit("root", map[string]string{
		"README.md":   "one\ntwo\nthree\n",
		"gone.txt":    "-- a comment\n",
		"blåbär a.js": "a\n",
		"bin":         "\x00\x01",
	})
	base := r.Git("rev-parse", "HEAD")
	r.Git("rm", "-q", "gone.txt")
	r.Commit("edit", map[string]string{
		"README.md":   "one\n2\nthree\nfour",
		"blåbär a.js": "b\n",
		"bin":         "\x00\x02",
	})
	// Settings that change what git diff prints.
	r.Git("config", "diff.noprefix", "true")
	r.Git("config", "diff.context", "0")
	repo, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.Patch(context.Background(), base, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	show := func(path string) string {
		var b strings.Builder
		for _, h := range got[path] {
			b.WriteString("@")
			for _, l := range h {
				fmt.Fprintf(&b, "%c%d,%d %s|", l.Op, l.Old, l.New, l.Text)
			}
		}
		return b.String()
	}
	for path, want := range map[string]string{
		"README.md":   "@ 1,1 one|-2,0 two|+0,2 2| 3,3 three|+0,4 four|",
		"gone.txt":    "@-1,0 -- a comment|",
		"blåbär a.js": "@-1,0 a|+0,1 b|",
		"bin":         "",
	} {
		if s := show(path); s != want {
			t.Errorf("%s:\n got %s\nwant %s", path, s, want)
		}
	}
	if len(got) != 3 {
		t.Errorf("%d files, want 3", len(got))
	}
	if _, err := repo.Patch(context.Background(), "nope", "HEAD"); err == nil {
		t.Error("no error for an unknown commit")
	}
}
