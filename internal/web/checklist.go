package web

import "huginn/internal/review"

// checklistJSON is everything the merge request changes, to check off part
// by part, as review.Checklist has it.
type checklistJSON struct {
	Stack    []stackedPackageJSON `json:"stack"`
	Packages []packageCheckJSON   `json:"packages"`
	Changes  []changeCheckJSON    `json:"changes"` // in the order of the report's
	Files    []fileCheckJSON      `json:"files"`
}

type stackedPackageJSON struct {
	Package string `json:"package"`
	Layer   int    `json:"layer"`
}

// packageCheckJSON is what to check in one package: first, rest and tests
// index the changes, and notes the focus.
type packageCheckJSON struct {
	Package string          `json:"package"`
	New     bool            `json:"new,omitempty"`
	Gone    bool            `json:"gone,omitempty"`
	Doc     string          `json:"doc"`
	First   []int           `json:"first"`
	Rest    []int           `json:"rest"`
	Tests   []int           `json:"tests"`
	Notes   []int           `json:"notes"`
	Outside []fileCheckJSON `json:"outside"`
}

type changeCheckJSON struct {
	Doc      string        `json:"doc"`
	Diff     *diffJSON     `json:"diff,omitempty"`
	Evidence *evidenceJSON `json:"evidence,omitempty"`
}

// fileCheckJSON is a file to check by its lines; left counts the changed
// lines its hunks leave out.
type fileCheckJSON struct {
	Path    string         `json:"path"`
	OldPath string         `json:"oldPath,omitempty"`
	Added   int            `json:"added"`
	Removed int            `json:"removed"`
	Binary  bool           `json:"binary,omitempty"`
	Gone    bool           `json:"gone,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Hunks   []diffHunkJSON `json:"hunks"`
	Left    int            `json:"left,omitempty"`
}

func checklistOf(c *review.Checklist) *checklistJSON {
	if c == nil {
		return nil
	}
	out := &checklistJSON{
		Stack:    make([]stackedPackageJSON, len(c.Stack)),
		Packages: make([]packageCheckJSON, len(c.Packages)),
		Changes:  make([]changeCheckJSON, len(c.Changes)),
		Files:    fileChecksJSON(c.Files),
	}
	for i, p := range c.Stack {
		out.Stack[i] = stackedPackageJSON(p)
	}
	for i, p := range c.Packages {
		out.Packages[i] = packageCheckJSON{
			Package: p.Package, New: p.New, Gone: p.Gone, Doc: p.Doc,
			First: orEmpty(p.First), Rest: orEmpty(p.Rest), Tests: orEmpty(p.Tests), Notes: orEmpty(p.Notes),
			Outside: fileChecksJSON(p.Outside),
		}
	}
	for i, ch := range c.Changes {
		out.Changes[i] = changeCheckJSON{Doc: ch.Doc, Diff: diffOf(ch.Diff), Evidence: evidenceOf(ch.Evidence)}
	}
	return out
}

func fileChecksJSON(fs []review.FileCheck) []fileCheckJSON {
	out := make([]fileCheckJSON, len(fs))
	for i, f := range fs {
		out[i] = fileCheckJSON{
			Path: f.Path, OldPath: f.OldPath, Added: f.Added, Removed: f.Removed,
			Binary: f.Binary, Gone: f.Gone, Reason: f.Reason, Hunks: hunksJSON(f.Hunks), Left: f.Left,
		}
	}
	return out
}
