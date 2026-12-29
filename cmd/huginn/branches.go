package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"huginn/internal/branches"
	"huginn/internal/git"
)

// compareBranches prints how the unmerged branches get along, two by two.
func compareBranches(ctx context.Context, stdout, stderr io.Writer, args []string) error {
	fs := flag.NewFlagSet("branches", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "repository directory")
	base := fs.String("base", "", "`revision` the branches are to be merged into (default the remote's default branch)")
	limit := fs.Int("n", 30, "compare at most the `count` branches committed to last; 0 for all")
	if err := fs.Parse(args); err != nil {
		return err
	}

	repo, err := git.Open(ctx, *dir)
	if err != nil {
		return err
	}
	rep, err := branches.Compare(ctx, repo, branches.Options{Base: *base, Names: fs.Args(), Limit: *limit})
	if err != nil {
		return err
	}
	for _, s := range rep.Skipped {
		fmt.Fprintf(stderr, "warning: left out %s: %v\n", s.Branch, s.Err)
	}
	if n := len(rep.ParseErrors); n > 0 {
		fmt.Fprintf(stderr, "warning: %s; changes and references may be missing\n", plural(n, "syntax error"))
	}
	w := &printer{w: stdout}
	printBranches(w, rep)
	return w.err
}

func printBranches(w *printer, rep *branches.Report) {
	counts := map[branches.Relation]int{}
	for _, p := range rep.Pairs {
		counts[p.Relation]++
	}
	w.printf("%s compared, to be merged into %s", pluralBranches(len(rep.Branches)), rep.Base)
	if rep.Omitted > 0 {
		w.printf(" · %d older left out (see -n)", rep.Omitted)
	}
	w.printf("\n%s: %d conflict · %d risk · %d stacked · %d independent\n", plural(len(rep.Pairs), "pair"),
		counts[branches.Conflict], counts[branches.Risk], counts[branches.Stacked], counts[branches.Independent])

	for _, p := range rep.Pairs {
		if p.Relation == branches.Conflict || p.Relation == branches.Risk {
			printBranchPair(w, p)
		}
	}
	printQuiet(w, rep, branches.Stacked, "Stacked, the first containing the second", " ⊃ ")
	printQuiet(w, rep, branches.Independent, "Independent, as far as names go", " ↔ ")
	if len(rep.Landed) > 0 {
		w.printf("\nNo Go symbol changes that %s lacks\n", rep.Base)
		for _, b := range rep.Landed {
			w.printf("  %s\n", b)
		}
	}
}

// printQuiet lists the pairs of relation rel, about which there is no more
// to say.
func printQuiet(w *printer, rep *branches.Report, rel branches.Relation, title, sep string) {
	for _, p := range rep.Pairs {
		if p.Relation != rel {
			continue
		}
		if title != "" {
			w.printf("\n%s\n", title)
			title = ""
		}
		w.printf("  %s%s%s\n", p.A, sep, p.B)
	}
}

func printBranchPair(w *printer, p branches.Pair) {
	w.printf("\n[%s] %s ↔ %s\n", p.Relation, p.A, p.B)
	for _, o := range p.Overlaps {
		verb := "change"
		if o.Duplicate {
			verb = "add"
		}
		w.printf("  both %s %s\n", verb, o.A.Name)
		for _, side := range []struct {
			branch string
			edit   branches.Edit
		}{{p.A, o.A}, {p.B, o.B}} {
			name := ""
			if side.edit.Name != o.A.Name {
				name = "  as " + side.edit.Name
			}
			w.printf("      %s: %s  %s:%d%s\n", side.branch, strings.ReplaceAll(side.edit.Flags.String(), "|", ", "),
				side.edit.Path, side.edit.Line, name)
		}
	}
	for _, r := range p.Risks {
		note := ""
		if !r.Breaking {
			note = " (behavior only)"
		}
		start, in := "use", "in "
		if r.Implements {
			start, in = "implement", "by "
		}
		w.printf("  %s %s %s, which %s starts to %s%s\n", r.Changer, r.Change, r.Name, r.User, start, note)
		for _, u := range r.Uses {
			approx := ""
			if u.Approximate {
				approx = "  (approx.)"
			}
			w.printf("      %s%s  %s:%d%s\n", in, u.Name, u.Path, u.Line, approx)
		}
	}
}

func pluralBranches(n int) string {
	if n == 1 {
		return "1 branch"
	}
	return fmt.Sprintf("%d branches", n)
}
