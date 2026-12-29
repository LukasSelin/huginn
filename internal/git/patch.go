package git

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
)

// PatchHunk is a run of changed lines of a text file, with a few unchanged
// ones around it, as git diff shows it.
type PatchHunk []PatchLine

// PatchLine is one line of a hunk: Op is ' ', '+' or '-', and Old and New
// are its number on each side, 0 on the side it is not on.
type PatchLine struct {
	Op       byte
	Old, New int
	Text     string
}

// Patch returns the lines that differ between the trees of the commits base
// and head, by file: its path at the head, or at the base for one the head
// does not have. Renames are found as DiffRange finds them. A file without
// changed lines, such as a binary one, is not in it.
func (r *Repo) Patch(ctx context.Context, base, head string) (map[string][]PatchHunk, error) {
	// The output is parsed, so whatever the user's configuration does to
	// the prefixes, the context or submodules is undone.
	cmd := r.command(ctx, "diff", "--patch", "-M", "--unified=3", "--inter-hunk-context=0",
		"--src-prefix=a/", "--dst-prefix=b/", "--submodule=short",
		"--no-color", "--no-relative", "--no-ext-diff", "--no-textconv",
		"--end-of-options", base, head, "--")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, gitError(cmd, err, &stderr)
	}
	p := patchParser{files: map[string][]PatchHunk{}}
	for line := range strings.Lines(string(out)) {
		if err := p.line(strings.TrimSuffix(line, "\n")); err != nil {
			return nil, fmt.Errorf("git diff: %w", err)
		}
	}
	return p.files, nil
}

// patchParser reads a patch line by line.
type patchParser struct {
	files            map[string][]PatchHunk
	path             string // of the file being read
	old, new         int    // the next line's number on each side
	oldLeft, newLeft int    // lines of the hunk still to come on each side
}

func (p *patchParser) line(s string) error {
	if p.oldLeft > 0 || p.newLeft > 0 {
		return p.hunkLine(s)
	}
	switch {
	case strings.HasPrefix(s, "--- "), strings.HasPrefix(s, "+++ "):
		// The new side comes last, and names the file unless it is gone.
		if path := patchPath(s[4:]); path != "" {
			p.path = path
		}
	case strings.HasPrefix(s, "@@ "):
		return p.hunkHeader(s)
	}
	return nil
}

// hunkHeader starts a hunk: "@@ -12,3 +12,4 @@ func F() {".
func (p *patchParser) hunkHeader(s string) error {
	f := strings.Fields(s)
	if len(f) < 4 || !strings.HasPrefix(f[1], "-") || !strings.HasPrefix(f[2], "+") {
		return fmt.Errorf("unexpected hunk header %q", s)
	}
	var err error
	if p.old, p.oldLeft, err = hunkSpan(f[1][1:]); err != nil {
		return err
	}
	if p.new, p.newLeft, err = hunkSpan(f[2][1:]); err != nil {
		return err
	}
	p.files[p.path] = append(p.files[p.path], nil)
	return nil
}

// hunkSpan reads "12,3", or "12" for a single line.
func hunkSpan(s string) (start, n int, err error) {
	at, count, ok := strings.Cut(s, ",")
	if start, err = strconv.Atoi(at); err != nil {
		return 0, 0, err
	}
	if !ok {
		return start, 1, nil
	}
	n, err = strconv.Atoi(count)
	return start, n, err
}

func (p *patchParser) hunkLine(s string) error {
	if strings.HasPrefix(s, `\`) {
		return nil // "\ No newline at end of file"
	}
	l := PatchLine{Op: ' '}
	if s != "" {
		l.Op, l.Text = s[0], s[1:]
	}
	if l.Op != ' ' && l.Op != '+' && l.Op != '-' {
		return fmt.Errorf("unexpected line %q", s)
	}
	if l.Op != '+' {
		l.Old = p.old
		p.old++
		p.oldLeft--
	}
	if l.Op != '-' {
		l.New = p.new
		p.new++
		p.newLeft--
	}
	hs := p.files[p.path]
	hs[len(hs)-1] = append(hs[len(hs)-1], l)
	return nil
}

// patchPath reads the path of a "---" or "+++" line, "" for /dev/null. git
// quotes a path with unusual characters as C does, and ends one with a
// space in a tab.
func patchPath(s string) string {
	s = strings.TrimSuffix(s, "\t")
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			s = u
		}
	}
	if s == "/dev/null" {
		return ""
	}
	_, path, _ := strings.Cut(s, "/")
	return path
}
