// Command huginn explores a Go repository's history symbol by symbol.
//
//	huginn symbols [-C dir] [-branch rev] [-max-count n] [-tests] [-no-cache] name
//
// prints the life of every symbol whose qualified name is name, e.g.
// "ParseFile" or "(*Indexer).Visit", newest change first.
//
//	huginn serve [-C dir] [-branch rev] [-tests] [-no-cache] [-caps=false] [-addr host:port]
//
// indexes the history and serves the journey, layers, map, health and
// review pages in a browser.
//
//	huginn story [-C dir] [-branch rev] [-tests] [-no-cache] [-moments]
//
// prints the history told in chapters, as the journey page tells it.
//
// They keep the walked history in .git/huginn, so that the next run only
// walks commits it has not seen; -no-cache walks everything afresh. serve
// also keeps the responses it built for the last history it indexed, so that
// serving the same commits and tags again starts without rebuilding them.
//
//	huginn semdiff [-C dir] [-include-generated] [-callers n] rev
//
// prints the semantic diff of one commit: its changed symbols, their
// callers, the blast radius and the files that changed only in formatting.
//
//	huginn review [-C dir] [-base rev] [-head rev] [-format text|markdown|json] [-diff n] [-caps=false] [folder ...]
//
// prints what a merge request changes, compared from its merge base with
// the branch it goes into: the code it adds or edits that reaches the
// network, files or other programs, as capslock traces it, the code that
// depends on what it changed, and the imports and references between
// packages it starts and stops. Folders limit the report to their code;
// callers and relations are still found across the whole repository.
//
//	huginn silos [-C dir] [-branch rev] [-no-cache] [-n count] [-leaves name,...]
//
// ranks the packages and symbols few people know that much depends on, and
// the pairs coupled across who knows what; with -leaves, what the named
// authors would leave orphaned or resting on one person.
//
//	huginn affinity [-C dir] [-branch rev] [-tests] [-no-cache] [-months n] [-hub share] [-min-co n] [-n count] [-json] [type]
//
// prints a type's methods against its fields, clustered into the blocks
// that could become types of their own, with how the methods change
// together, who calls them and what their names share; without a type, the
// types that look like they do too much.
//
//	huginn branches [-C dir] [-base rev] [-n count] [branch ...]
//
// compares the unmerged branches two by two: which change the same symbols,
// and which change something that the other starts to refer to, a break that
// git merges without a conflict. Named branches limit it to their pairs.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"huginn/internal/capslock"
	"huginn/internal/git"
	"huginn/internal/lineage"
	"huginn/internal/review"
	"huginn/internal/web"
)

const usage = `usage:
  huginn symbols [-C dir] [-branch rev] [-max-count n] [-tests] [-no-cache] name
  huginn serve [-C dir] [-branch rev] [-tests] [-no-cache] [-caps=false] [-addr host:port]
  huginn story [-C dir] [-branch rev] [-tests] [-no-cache] [-moments]
  huginn semdiff [-C dir] [-include-generated] [-callers n] rev
  huginn review [-C dir] [-base rev] [-head rev] [-format text|markdown|json] [-callers n] [-diff n] [-caps=false] [folder ...]
  huginn silos [-C dir] [-branch rev] [-no-cache] [-n count] [-leaves name,...]
  huginn affinity [-C dir] [-branch rev] [-tests] [-no-cache] [-months n] [-hub share] [-min-co n] [-n count] [-json] [type]
  huginn branches [-C dir] [-base rev] [-n count] [branch ...]`

func main() {
	cmds := map[string]func(context.Context, io.Writer, io.Writer, []string) error{
		"symbols":  symbols,
		"serve":    serve,
		"semdiff":  semanticDiff,
		"review":   reviewMergeRequest,
		"story":    tell,
		"silos":    listSilos,
		"affinity": showAffinity,
		"branches": compareBranches,
	}
	if len(os.Args) < 2 || cmds[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := cmds[os.Args[1]](ctx, os.Stdout, os.Stderr, os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "huginn:", err)
		os.Exit(1)
	}
}

func symbols(ctx context.Context, stdout, stderr io.Writer, args []string) error {
	fs := flag.NewFlagSet("symbols", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "repository directory")
	branch := fs.String("branch", "", "revision to walk (default HEAD)")
	maxCount := fs.Int("max-count", 0, "index only the newest `n` commits; 0 for all")
	tests := fs.Bool("tests", false, "include symbols declared in _test.go files")
	noCache := fs.Bool("no-cache", false, "walk all history instead of reusing .git/huginn")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("want one symbol name, got %d", fs.NArg())
	}

	repo, err := git.Open(ctx, *dir)
	if err != nil {
		return err
	}
	opts, err := buildOptions(ctx, repo, *branch, *tests, *noCache)
	if err != nil {
		return err
	}
	opts.MaxCount = *maxCount
	start := time.Now()
	h, err := lineage.Build(ctx, repo, opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "indexed %d live symbols in %v%s\n", h.Live(), time.Since(start).Round(time.Millisecond), cacheNote(opts.Cache))

	found := h.Find(fs.Arg(0))
	if len(found) == 0 {
		return fmt.Errorf("no symbol named %q", fs.Arg(0))
	}
	for i, s := range found {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		printSymbol(stdout, s)
	}
	return nil
}

// buildOptions returns the options for indexing repo, with the cache in its
// git directory unless noCache is set.
func buildOptions(ctx context.Context, repo *git.Repo, branch string, tests, noCache bool) (lineage.BuildOptions, error) {
	opts := lineage.BuildOptions{Options: git.Options{Branch: branch}, Tests: tests}
	if noCache {
		return opts, nil
	}
	gitDir, err := repo.GitDir(ctx)
	if err != nil {
		return opts, err
	}
	opts.Cache = lineage.NewCache(filepath.Join(gitDir, "huginn"))
	return opts, nil
}

// cacheNote describes how much of the last build came from the cache.
func cacheNote(c *lineage.Cache) string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf(" (%d commits cached, %d walked)", c.Hits, c.Walked)
}

func printSymbol(w io.Writer, s *lineage.Symbol) {
	cur := s.Latest()
	state := "alive"
	if !s.Alive() {
		state = "deleted"
	}
	fmt.Fprintf(w, "%s  %s:%d  %s  %d changes\n", cur.QualifiedName(), cur.Path, cur.StartLine, state, len(s.Events))
	for i := len(s.Events) - 1; i >= 0; i-- {
		e := s.Events[i]
		fmt.Fprintf(w, "  %s  %.7s  %-16s  %-22s  %s\n", e.Time.Format("2006-01-02"), e.SHA, e.Author, e.Flags, e.Summary())
	}
}

func serve(ctx context.Context, stdout, stderr io.Writer, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "repository directory")
	branch := fs.String("branch", "", "revision to walk (default HEAD)")
	tests := fs.Bool("tests", false, "include symbols declared in _test.go files")
	noCache := fs.Bool("no-cache", false, "walk all history instead of reusing .git/huginn")
	addr := fs.String("addr", "localhost:7878", "address to listen on")
	caps := fs.Bool("caps", true, "have reviews trace with capslock which changed functions reach the network, files or other programs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	repo, err := git.Open(ctx, *dir)
	if err != nil {
		return err
	}
	opts, err := buildOptions(ctx, repo, *branch, *tests, *noCache)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	srv := web.New(repo, filepath.Base(abs), opts)
	if *caps {
		tool, findErr := capslock.Find()
		if findErr != nil {
			fmt.Fprintf(stderr, "huginn: %v, to see in reviews which changes reach outside the process\n", findErr)
		} else {
			srv.SetTracer(review.NewTracer(tool))
		}
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "huginn: serving http://%s\n", ln.Addr())
	go func() {
		start := time.Now()
		if err := srv.Index(ctx); err != nil {
			fmt.Fprintln(stderr, "huginn: indexing:", err)
			return
		}
		fmt.Fprintf(stderr, "huginn: indexed in %v%s\n", time.Since(start).Round(time.Millisecond), cacheNote(opts.Cache))
	}()

	// Without a header timeout, a client that opens connections and never
	// finishes its request headers holds them open indefinitely.
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = hs.Close() // Serve returns ErrServerClosed either way
	}()
	if err := hs.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	return nil
}
