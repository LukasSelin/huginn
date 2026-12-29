package git

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// Branch is a local or remote-tracking branch.
type Branch struct {
	Name  string // as git shortens it: "feature", or "origin/feature" for a remote-tracking one
	Short string // Name without the remote
	Head  string // full commit hash
}

// Unmerged returns the local and remote-tracking branches holding commits
// that rev does not, those committed to most recently first, without the
// remotes' HEADs.
func (r *Repo) Unmerged(ctx context.Context, rev string) ([]Branch, error) {
	into, err := r.resolve(ctx, rev, "commit")
	if err != nil {
		return nil, err
	}
	cmd := r.command(ctx, "for-each-ref", "--sort=-committerdate", "--no-merged="+into,
		"--format=%(objectname) %(refname) %(symref)", "refs/heads", "refs/remotes")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, gitError(cmd, err, &stderr)
	}
	var branches []Branch
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) == 3 {
			continue // another name for a branch, such as origin/HEAD
		}
		if len(f) != 2 {
			return nil, fmt.Errorf("git for-each-ref: bad entry %q", line)
		}
		b := Branch{Head: f[0]}
		if name, ok := strings.CutPrefix(f[1], "refs/heads/"); ok {
			b.Name, b.Short = name, name
		} else {
			b.Name = strings.TrimPrefix(f[1], "refs/remotes/")
			_, b.Short, _ = strings.Cut(b.Name, "/")
		}
		branches = append(branches, b)
	}
	return branches, nil
}
