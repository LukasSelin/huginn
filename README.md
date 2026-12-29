# huginn

huginn shows a Go repository's git history per symbol instead of per line.
It parses every commit's Go files with the Go AST, works out which functions,
methods, types, vars and consts were added, deleted, renamed, moved, or had
their signature or body changed, and follows each declaration through renames
and moves under one stable ID. You can then read the life of `(*Indexer).Visit`
as one timeline, browse it per directory in a web UI, or ask what one commit
did semantically and who calls what it touched.

Formatting-only edits (gofmt runs, comment changes) produce no symbol changes,
so they don't clutter a symbol's history.

## Install and build

huginn needs Go 1.27.1 or later and git 2.31 or later on `PATH`; it drives the
git CLI rather than reading the object store itself.

The module path is plain `huginn`, so install from a checkout:

```bash
git clone https://github.com/LukasSelin/huginn.git
cd huginn
go install ./cmd/huginn
```

To build a binary in place and run the tests instead:

```bash
go build -o huginn ./cmd/huginn
go test ./...
```

## Usage

```
huginn symbols [-C dir] [-branch rev] [-tests] [-no-cache] name
huginn serve [-C dir] [-branch rev] [-tests] [-no-cache] [-caps=false] [-addr host:port]
huginn semdiff [-C dir] [-include-generated] [-callers n] rev
huginn review [-C dir] [-base rev] [-head rev] [-format text|markdown|json] [-callers n] [-caps=false] [-history] [folder ...]
huginn silos [-C dir] [-branch rev] [-no-cache] [-n count] [-leaves name,...]
huginn affinity [-C dir] [-branch rev] [-tests] [-no-cache] [-months n] [-hub share] [-min-co n] [-n count] [-json] [type]
huginn branches [-C dir] [-base rev] [-n count] [branch ...]
```

`-C` points at the repository (default: the current directory), `-branch`
picks the revision to walk (default `HEAD`), and `-tests` keeps symbols
declared in `_test.go` files, which are left out by default.

### `huginn symbols`

Prints the life of every symbol whose qualified name matches, newest change
first. Methods are named as Go writes them: `(*Repo).Walk`, `Point.String`.
Run against this repository:

```
$ huginn symbols '(*Repo).Walk'
indexed 210 live symbols in 249ms (0 commits cached, 4 walked)
(*Repo).Walk  internal/git/walk.go:110  alive  2 changes
  2026-10-14  37dff2f  Lukas Selin       body                    stmts 45 → 2, cyclomatic 13 → 1
  2026-10-14  4861e4f  Lukas Selin       added                   func (*Repo) Walk(ctx context.Context, opts Options, fn func(*Commit) error) (err error)
```

### `huginn serve`

Indexes the history in the background and serves the journey, layers, map,
health, review and affinity pages at `http://localhost:7878`, opening on
the journey; the others are at `/layers`, `/map`, `/health`, `/review` (see
[`huginn review`](#huginn-review)) and `/affinity` (see
[`huginn affinity`](#huginn-affinity)). While indexing, the pages show
progress. Once the history is indexed, the server encodes and gzips the
responses the pages open with (the journey and the layers at every
step, the health report and knowledge silos, the map's preset windows)
before it reports ready, then the per-directory views in the background, so
the pages draw from memory.

The journey opens on the architecture being built: playback stacks the
packages in 3D, as the layers page draws them. Switch its view to *Map* (or
press `M`, and `A` to come back) to watch the packages as bubbles on the
journey map instead.
It starts above, where the stack is the journey map, and comes down to the
side as layers appear, turning slowly while it plays; each package drops
onto its layer as it is born and flashes when it moves to another. Story
mode, chapters, key moments, the Edits and Knowledge colours, the author
filter and the video export all work in it; drag to turn it yourself, or
pick *Auto* to hand the camera back.

The layers page stacks the packages in 3D, frame by frame: a package that
refers to no other package of the repository sits on the bottom layer, and
every other one a layer above the highest package it refers to, so every
reference points down. Each package keeps its place on the journey map
within its layer, so the view from above is the journey map and the view
from the side is the architecture's layering. Packages that refer to each
other in a cycle, which Go allows only through tests or build variants,
share a layer and the references between them are drawn red. Drag to turn
the view, scroll to zoom, and point at or pick a package to light up what
it refers to and what refers to it. Choose one of those references, in
the list or by clicking its line, to see what makes it up: the symbols
on the one side that refer to the other, the names they use there, and
how strong it is against the package's other references; each symbol
links to the journey, following it.

The affinity page shows what `huginn affinity` prints for one type, picked
from the types that look like they do too much: the methods against the
fields, shaded where a method uses a field of its own block, with a toggle
back to the order they were declared in to see the blocks scatter; point at
a method to light up its fields and the methods it calls. Below come the
blocks, the findings, the suggested order, the change coupling as a grid
of the methods that changed together, the clients with the interfaces they
could declare, and the names. A followed type or method on the journey
links to it. The report is built when first asked for and kept.

```
$ huginn serve
huginn: serving http://127.0.0.1:7878
huginn: indexed in 65ms (4 commits cached, 0 walked)
```

The UI is backed by a small JSON API:

| Route | Returns |
| --- | --- |
| `GET /api/status` | indexing progress, then live/total symbol counts and the time span |
| `GET /api/symbol/{id}` | one symbol's declaration and its full list of events |
| `GET /api/health` | trends over the whole history (exported symbols, complexity, restructuring, survival, test lines), hotspot files and owners |
| `GET /api/silos` | knowledge silos: packages and symbols ranked by concentration × criticality, each with its reasons, everyone's share of the live code, and pairs coupled across knowledge boundaries |
| `GET /api/silos/leave?author=name` | what would be orphaned or rest on one person if the named authors (repeat `author` for several) left now, ranked as a hand-over list |
| `GET /api/layers?step=commit\|week\|month` | every frame's live packages with their layer, and the references between them, marking those that run within a cycle; packages carry the journey's map layout |
| `GET /api/affinity/types?months=n` | the struct types with methods, ranked by how much they seem to do, with edits counted over the last `n` months (12; 0 for all history) |
| `GET /api/affinity?type=id\|name=dir.Type&months=n` | one type's affinity report, as `huginn affinity -json` prints it: the matrix, blocks, findings, change coupling, clients, names, suggested order and disagreements |
| `GET /api/review?head=rev&base=rev&path=dir` | a merge request's review, as `huginn review` reports it, with what to look at first under `focus`, each item with the lines it changes under `diff`, and how many of all changed lines are to be read first under `reading`: `head` defaults to `HEAD`, `base` to the remote's default branch, and `path`, repeated, limits it to folders; works while indexing. With `caps=1`, and capslock on `PATH`, it also traces what the change reaches outside the process, under each item's `capabilities`, with the call the first of them leaves the changed code by under `exit` (items leaving by the same call come one after another), where the group's paths meet under `through`, and on each capability `leavesChange` and `leaves`, the steps of its path leaving the changed code and the repository's, and `throughAt`, the step passing where they meet, and says so in `traced`. Once the history is indexed, each item editing existing code has under `history` what the history says of its symbol before the change: `edits` and `fixes`, `known`, `familiarity`, `departed` and `firstEdit`, the `factor` it multiplies the item's rank by, the `notes` saying why and under `missing` the symbols it usually changes with that the change leaves alone; what it says of the review as a whole, that every edit is its author's first, is under `historyNote`. With or without the history, each function or method on an item has under `evidence` what the tests say of it: `calling`, `changed`, `nearby`, `factor` and `note`. The page's other views come as `paths` (what each edit does to its function's paths), `parts` (the changed functions split into parts to read one at a time) and `layers` (the packages the change touches on the layers of the whole codebase) |
| `GET /api/review/options?head=rev` | what the review page offers to pick from: the branch checked out, the default target, every branch, and the directories holding Go code at `head` |

### `huginn silos`

Ranks the live code by knowledge risk, as the health page's *Knowledge
silos* section does. Who knows what comes from the same knowledge model the
journey uses: each author's weight in a symbol grows with what they wrote
and rewrote of it, fades with a half-life of about six months, and counts as
orphaned once they have not committed for six months (as of the last
commit). Test code is left out.

- **Silos.** For every live symbol and package: the top knower still around
  and their share, the bus factor (the fewest people still around who hold
  more than half of what those people know), and the *concentration*, the
  share lost if the top knower left. It is multiplied by a *criticality*
  made of fan-in (distinct callers, three times for callers in other
  packages, half for method calls matched by name only), cyclomatic
  complexity and semantic edits, each on a log scale.
- **`-leaves name,...`** treats the named authors as gone now and lists what
  would be orphaned (the people left would know less than a third of it) or
  would newly rest on one person, ranked by the share lost × criticality:
  the order to hand things over in.
- **Coupled across knowledge boundaries.** Symbol and package pairs that
  refer to each other or change in the same commits (each commit weighted by
  1/(n−1) for the n units it changed, huge commits left out), whose
  knowers' weights have a cosine similarity of at most 25%.

```
$ huginn silos -n 2
analyzed 673 live symbols in 46ms (39 commits cached, 0 walked)
as of 2026-10-27 · 1 author

Package silos (2 of 11)
   394.0  internal/ast
          Lukas Selin holds 100% · bus factor 1 · 392 call sites from 45 callers in 8 other packages (8 approx.) · cyclomatic 315 · 110 edits
   267.4  internal/journey
          Lukas Selin holds 100% · bus factor 1 · 33 call sites from 8 callers in 2 other packages (2 approx.) · cyclomatic 360 · 122 edits
…
```

### `huginn affinity`

Looks for the seams inside a type that does too much, by asking what is
already grouped together in it from four sides. Where they agree, there is
a type to extract.

- **The affinity matrix.** Every method against every field, marked R or W
  for read and written; atomic, `sync.Map`, `bytes.Buffer` and
  `strings.Builder` fields count as written through their mutating methods
  (`Store`, `Add`, `WriteString`, …). Each field gets a class: *state*
  (written by methods), *configuration* (never written), *collaborator* (a
  pointer, func, channel or interface never written), *temporary* (used
  only within one writer's calls), *infrastructure* (locks, loggers) or
  *unused*. A configuration or collaborator field most methods use is a
  *hub* and is set aside, as it would join everything. The state written
  by the same methods forms the core and other blocks of state; the other
  fields form service blocks with the methods that use them, and a service
  block called only from another is merged into it. A method writing state
  stays with it, a method reading state while using a service goes with the
  service (it can take the state as parameters), a method that only calls
  others joins their block if they share one and is a *bridge* otherwise,
  and one touching no field and calling no method is *free*. Every
  placement says why, and the rows and columns are reordered block by
  block.
- **Findings.** Glue methods (writing state and using a service: split them
  first), state written from two blocks, methods without which a block
  falls in two, bridges, free methods and the parameter type they share,
  hubs, methods needing only a hub, temporaries, fields always used
  together, getters through which code elsewhere works on a field, and
  unused fields. LCOM4 counts the groups of methods linked by a field or a
  call before the hubs and bridges are set aside; the block count is the
  same after.
- **Change coupling.** Which methods changed in the same commits in the
  last `-months` (12; 0 for all history), each commit weighted by 1/(n−1)
  for the n methods it changed. The commit that added the type and those
  changing more than half its methods (at least five), such as a receiver
  rename, are left out. Pairs that changed together at least `-min-co`
  times (2) across blocks are explained: one reaches the other through its
  calls (the boundary may be wrong), both read the same field (a rule may
  be duplicated), or neither (a concept is missing). Each block also lists
  the symbols elsewhere that changed with it in small commits.
- **Clients.** The packages, and the files of the type's own package, that
  call its methods or use them as values, grouped into roles by the
  methods they share. A client using one block is clean; one spanning
  several is a use case for a facade. Each package gets the interface it
  could declare for what it uses, so it depends on those methods only.
  Methods nothing calls are listed, with the interface they may implement.
- **Names.** Words the members' names share, fields used by exactly the
  same methods, fields that look like modes, and whether the groups the
  fields were declared in fall within one block.

It ends with an order of extractions (free methods first, then the blocks
that own their writes, most changed first) and the places where the
signals disagree. Without a type, it ranks the struct types by how much
they seem to do. `-json` prints the same report as the web page reads. Run
against this repository:

```
$ huginn affinity Server
type internal/web.Server  internal/web/server.go:36
28 methods · 12 fields · LCOM4 1 → 4 blocks · 16 commits in 12 months

                   index
                   ┆  done
                   ┆  ┆  err
                   ┆  ┆  ┆  settled
                   ┆  ┆  ┆  ┆  │ repo
                   ┆  ┆  ┆  ┆  │ ┆  reports
                   ┆  ┆  ┆  ┆  │ ┆  ┆  build
                   ┆  ┆  ┆  ┆  │ ┆  ┆  ┆  │ name
                   ┆  ┆  ┆  ┆  │ ┆  ┆  ┆  │ ┆  │ ui
                   ┆  ┆  ┆  ┆  │ ┆  ┆  ┆  │ ┆  │ ┆  uiEncoded
                   ┆  ┆  ┆  ┆  │ ┆  ┆  ┆  │ ┆  │ ┆  ┆  ║ opts (hub)
                   ┆  ┆  ┆  ┆  │ ┆  ┆  ┆  │ ┆  │ ┆  ┆  ║ ┆  settle (infra)
A  Index           W  W  W  W  │ R  ·  ·  │ ·  │ ·  ·  ║ R  R   → historyKey, pageURLs, detailURLs, loadSaved, +2
A  Handler         R  ·  ·  ·  │ ·  ·  ·  │ ·  │ ·  ·  ║ ·  ·   → commit (value), status (value), file, indexRoutes
B  buildReport     ·  ·  ·  ·  │ R  ·  ·  │ ·  │ ·  ·  ║ R  ·
B  commit          R  ·  ·  ·  │ R  R  R  │ ·  │ ·  ·  ║ ·  ·
…
E  health          ·  ·  ·  ·  │ ·  ·  ·  │ ·  │ ·  ·  ║ R  ·
…
br journeyAPI      ·  ·  ·  ·  │ ·  ·  ·  │ ·  │ ·  ·  ║ ·  ·   → story, journey
…
fn silosLeave      ·  ·  ·  ·  │ ·  ·  ·  │ ·  │ ·  ·  ║ ·  ·
…
Suggested order
  1. Move out journeySymbols, symbol, silosAPI and silosLeave: they touch no field and call no method
     all take *index
  2. Extract B (report): repo, reports and build with buildReport, commit, story and historyKey
     owns its writes · 5 edits in 4 commits · changes together 16% · its client uses only it · named report · 3 crossings
…
```

### `huginn branches`

Compares the unmerged branches, local and remote-tracking, two by two, to
find those that get in each other's way before they are merged. Git only
sees edits to the same lines. Two branches can merge without a conflict and
still not build, when one changes what the other has just started to use.

- **conflict**: both change the same symbol, and not to the same thing, or
  both add one of the same name.
- **risk**: one deletes, renames, moves to another package or changes the
  signature of a symbol, or removes, renames or retypes a struct field, that
  the other starts to refer to, in a function body, a signature, a type
  definition or a variable's initializer. An edited body or definition counts too,
  marked *behavior only*. So does adding a method to an interface, or
  changing one, that a type in the other branch starts to implement. References from before the branch are no risk:
  whoever changed the symbol could see them.
- **stacked**: one branch contains the other.
- **independent**: no interaction found. It is not proof: branches can still
  meet in shared data, in behavior or in files that are not Go.

Each branch counts with what it changed since its merge base with `-base`
(default: the remote's default branch), or since two branches parted when
they share unmerged commits. Changes the base already has are left out, so
that a squash-merged branch nobody deleted does not conflict with
everything. Name branches to see only their pairs; `-n` limits how many
branches are compared, those committed to last first (30; 0 for all). Test
code counts, since a test that stops building fails too; generated files do
not.

```
$ huginn branches
2 branches compared, to be merged into origin/master
1 pair: 0 conflict · 1 risk · 0 stacked · 0 independent

[risk] count-pairs ↔ min-share
  min-share changes the signature of cochange.Count, which count-pairs starts to use
      in health.pairs  internal/health/pairs.go:5
```

### `huginn semdiff`

Prints the semantic diff of one commit: each changed symbol with its old and
new signature, statement count and cyclomatic complexity, the declarations
that call it (`-callers` caps how many are listed), and the blast radius over
the whole tree, production code first with the call sites in tests counted
apart. Generated files are left out unless `-include-generated` is given.

```
$ huginn semdiff -callers 2 665b0d3
commit 665b0d3f6a481bb27c4f9e2f36db827db96164d3
…
    Treat generated sides of a file as absent instead of skipping it

+63 −28 lines → 5 semantic changes across 5 symbols
added 2 · body edit 3

Files
  internal/git/walk.go       +34 −28     4 symbols: added, body edit
  internal/git/walk_test.go  +29 −0      1 symbol: added

Changes

  [body edit] type git.parsed
    internal/git/walk.go:205
    - type parsed struct{f *ast.File; err error}
    + type parsed struct{ok bool; f *ast.File; err error}
    definition changed
    5 call sites
      git.(*walker).side  internal/git/walk.go:214  ×2
      git.(*walker).analyze  internal/git/walk.go:228  ×2
      … and 1 more

  [added] method git.(*walker).side
    internal/git/walk.go:214
    + func (*walker) side(isGo bool, path, hash string) (parsed, error)
    6 stmts · cyclomatic 6
    2 call sites
      git.(*walker).analyze  internal/git/walk.go:228  ×2
  …

Blast radius
  7 call sites (approx.) in 4 declarations, 1 package
    huginn/internal/git
  git.(*walker).side  internal/git/walk.go:214  ×3
  git.(*walker).analyze  internal/git/walk.go:228  ×2
  git.(*Repo).Walk  internal/git/walk.go:109  ×1 (approx.)
  git.(*walker).parse  internal/git/walk.go:280  ×1
```

When the commit starts or stops imports between the repository's packages,
or references from one package's declarations to another's, a *Relations*
section lists them, as `huginn review` does.

### `huginn review`

Reviews a merge request: everything its head changes since the merge base
with the branch it goes into, as one semantic diff. Point it at a folder to
review only that part of the repository:

```bash
huginn review services/billing                     # from inside the repository
huginn review ~/src/backend/services/billing       # the folder says which repository
huginn review -C ~/src/backend -head origin/feature services/billing
```

Folders are relative to `-C` (default: the current directory), and the
repository is the first folder's when `-C` is not given. Several folders, or
single files, can be given; none means the whole repository. A folder need
not exist in the working tree, since the merge request may add or remove it.

`-head` is the merge request's branch (default `HEAD`). `-base` is the
branch it goes into. Without it, huginn takes the target from GitLab's merge
request pipelines (`CI_MERGE_REQUEST_DIFF_BASE_SHA`, else
`origin/$CI_MERGE_REQUEST_TARGET_BRANCH_NAME`) or GitHub's pull request
workflows (`origin/$GITHUB_BASE_REF`), and otherwise the remote's default
branch (`origin/HEAD`, else `origin/main`, `origin/master`, `main` or
`master`). Either way the head is compared from the merge base, as the merge
request's own diff is.

The report puts first what to look at first, each with the lines of its
diff to read and what the diff does not show, then what the change
reaches, then what it is made of:

- **Look here first** lists, most important first, the production code
  the change adds or edits that reaches outside the process, the network,
  files, other programs or the operating system, with how it gets there
  (see [What reaches outside the process](#what-reaches-outside-the-process)),
  then the exported API the change breaks (a deleted, renamed or retyped
  symbol and its callers, or an interface's new methods and the
  implementers that lack them), then the existing production code it
  edits, the largest edits reaching the most call sites first, then the
  imports between packages it starts, and the warnings about the blocks of
  the types it touches. Each edit comes with what it does to the
  function's paths (see
  [Paths through a function](#paths-through-a-function)), the production
  code calling it, how many tests do, and the lines to read (see
  [The lines to read first](#the-lines-to-read-first)). An edit that only
  moves code out into functions it adds counts as a small one, however
  much it moves. New code, pure renames and moves, and tests are left out, the
  diff shows them whole, unless the new code reaches outside the process.
  Six edits, and six changes reaching outside, are listed; the rest are
  counted. A function no test calls, or one that gains branches while none
  of its tests changed, moves up among the edits and says so (see
  [What the tests say](#what-the-tests-say)). With the history indexed
  (`-history`), so does an edit of a symbol that was often fixed, that its
  author does not know, or that leaves alone a symbol it usually changes
  with (see [What the history says](#what-the-history-says)).
- **Impact** is the blast radius: the existing declarations anywhere in the
  repository that use what changed. Production code is counted first and
  listed first, and the call sites in tests are counted apart, since they
  often outnumber it many times. With folders, it says how much of the
  production code lies outside them, and in which packages; such callers
  are marked `outside`.
- **Relations** are the imports between packages that the merge request
  starts (`+`) and stops (`−`), each with the references along it, from a
  changed declaration to a declaration of the other package, and then the
  references it starts and stops along imports that stay. With folders,
  only relations with one end inside them are kept, and those that cross
  the boundary say so: *out of the scope* for a new dependency of the
  folder, *into the scope* for new code elsewhere that depends on it. A
  reference that follows a symbol the change renames counts as neither
  started nor stopped. Test files are left out, since nothing imports them;
  so are packages from outside the repository. References come from
  function bodies, so a package used only in signatures or type
  definitions shows the files that import it instead.
- **Files**, **Changes** and **Noise** are as in `huginn semdiff`, and each
  function the merge request edits or adds says what it does to the
  function's paths: an edit with its changed steps and ways out, a new
  function with how much it decides.

```
$ huginn review -base dbe0403 -head 371dfd2 -callers 1 internal/web
review 371dfd2 into dbe0403
from merge base dbe0403 · 1 commit
scope: internal/web

+208 −5 lines → 26 semantic changes across 26 symbols
added 18 · body edit 8

Look here first
  [edit] web.(*Server).indexRoutes  internal/web/server.go:131
      paths unchanged
      +2 stmts · called by web.(*Server).prebuild, web.(*Server).Handler · 1 in tests
  [edit] web.index  internal/web/server.go:54
      +1 field · used by web.prebuilt, web.(*Server).prebuild, web.(*Server).Index, 1 more · 2 in tests
  …
  [import] huginn/internal/web → huginn/internal/silos  internal/web/server.go:90
      new import · 4 references · out of the scope

Impact
  11 call sites (approx.) in 9 declarations, 2 packages · 11 more in tests
  outside the scope: 1 call site in 1 declaration, 1 package
    huginn/cmd/huginn
  web.(*Server).prebuild  internal/web/prebuilt.go:106  ×2
  web.(*Server).Index  internal/web/server.go:79  ×2
  main.serve  cmd/huginn/main.go:158  ×1 (approx., outside)
  … and 12 more

Relations
  + huginn/internal/web → huginn/internal/silos  (out of the scope)
      web.(*Server).Index → silos.Build  internal/web/server.go:90  ×1
      … and 3 more

Files
  internal/web/prebuilt.go       +1 −1       1 symbol: body edit
…
```

#### The lines to read first

A reviewer who has to find each symbol of *Look here first* in the diff
loses the thread on the way. So each item there comes with the lines it
changes, and the first line says how much of the whole that is:

```
$ huginn review -base fdb7373^1 -head fdb7373^2
…
Look here first
  91 of the 362 lines it changes are shown here, those to read first
  …
  [edit] ast.(*refCollector).declare  internal/ast/refs.go:265
      extracted into (*refCollector).assign · all 10 steps reappear
      −16 stmts · cyclomatic 22 → 13 · nothing calls it
      tests: no test calls it, and no test of its package changed
       @ func (r *refCollector) declare(n goast.Node) bool › switch x := n.(type)
    269       r.declareFields(x.Params)
    270       r.declareFields(x.Results)
        > … 23 lines now in (*refCollector).assign
    271 + case *goast.AssignStmt, *goast.IncDecStmt, *goast.UnaryExpr, *goast.SendStmt, *goast.RangeStmt:
    272 +     r.assign(x)
    273   case *goast.ValueSpec:
    274       for _, id := range x.Names {
```

The two sides compared are the declaration's, wherever they are. A
function moved to another file or renamed shows the lines edited on the
way, not all of it removed and added again; code indented or aligned anew
is not a change, except within a string; and three lines or more removed
here that a function the merge request adds has as they were, one after
the other, are one line saying where they went (`>`). After `@` come the
lines enclosing the hunk, what one would scroll up for. Line numbers are
those after the change.

At most 120 lines are shown over all items, unchanged ones around a change
included, so that they can be read in one go; `-diff n` sets another
number, and `-diff 0` shows none. Every item gets the hunk that matters
most in it before any gets a second. The call that takes the function
outside the process matters most, then a decision, way out or effect the
change adds, edits or removes, or a changed signature, then other code. A
hunk changing only comments is never shown. What is left out is counted
under its item: `… 12 more changed lines not shown`.

The edits listed are put in the order that takes the reader the least far
from one to the next: the weightiest first, then after each one that calls
it or that it calls, else one in the same file, else one in the same
package. Which six are listed does not depend on this.

`-format json` has the lines under each item's `Diff`: its `Hunks`, each
with `First` (whether it is among those to read first), `Within` and
`Lines` (`Op`, one of a space, `+`, `-` and `>`, `Old`, `New` and `Text`),
and how many lines it has `Changed` and `Shown`. `Reading`, at the top
level, has the same two for the merge request. `/api/review` has them in
lower camel case. The examples below leave the lines out.

#### What reaches outside the process

A path that ends at the network, a file, another program or the operating
system is the one tests rarely run for real: they stub it, or skip it. So
when Google's [capslock](https://github.com/google/capslock) is on `PATH`,
the review asks it which of the functions and methods the change adds or
edits can reach such a capability, and lists those first:

```bash
go install github.com/google/capslock/cmd/capslock@latest
```

```
Look here first
  [external] git.(*Repo).GoDirs  internal/git/range.go:228
      new method · 22 stmts · cyclomatic 8 · only tests use it · 1 in tests
      exec (new): exec.(*Cmd).Output  internal/git/range.go:236
  [external] web.(*Server).reviewAPI  internal/web/review.go:106
      new method · 13 stmts · cyclomatic 5 · nothing calls it
      exec (new): review.Build → git.(*Repo).Commits → exec.(*Cmd).Output  internal/git/walk.go:262
      network (new): http.Error  internal/web/review.go:124
```

Each line names a capability: `network`, `files`, `exec` (running a
program), `system calls`, `operating system`, a kind of system state the
code changes (`env`, `signals`), `cgo` or `arbitrary execution`.
Reflection, unsafe pointers, reading the environment and calls capslock
cannot analyse stay inside the process and are left out. Then come one
path there, from the changed function through the repository's own code to
the call that leaves it (`…` stands for calls skipped in another package
before the one capslock finds the capability in), and where that call is
made. *(new)* marks a capability the function did not reach at the merge
base: existing code that now reaches somewhere new comes first, then new
code, then edits of code that already did.

Several of the changed functions often reach outside through the same
changed code: entry points calling a helper the change adds or edits. The
functions whose paths leave the changed code by the same call, the one
the last changed function on them makes rather than the call deep in
unchanged code that finally leaves the repository, are listed together,
where the first of them would be. The group starts where their paths
meet: the first function on the path that all its entry points pass
through, those no other function in the group calls on its way out. From
there the path is named once, with where that function is declared, how
many changes reach outside through it, and where the path leaves the
changed code and the repository's. Each function's own path stops where
they meet:

```
Look here first
  [external] payments.Authorize → client.Do → http.Get  payments/payments.go:5
      3 changes reach outside through it, leaving the changed code at payments/payments.go:6 and the repository's at client/client.go:6
      payments.Authorize  payments/payments.go:5
          cyclomatic 1 → 2 · called by billing.Charge, billing.Refund
          network (new)
      billing.Charge  billing/billing.go:5
          +2 stmts · cyclomatic 1 → 2 · nothing calls it
          network (new): payments.Authorize
      billing.Refund  billing/billing.go:12
          new func · 1 stmt · cyclomatic 1 · nothing calls it
          network (new): payments.Authorize
```

A function is grouped by the call its first capability leaves the changed
code by, the capability the change makes or, of those, the furthest out;
its other ways out are listed in full. `-format json` gives each item's
call under `Exit` and where the group's paths meet under `Through`, and
each capability's `LastChanged`, the index on its path of the last
function the change adds or edits (field names are Go's; `/api/review`
spells them in lower camel case, `exit`, `through`, `leavesChange`, and
derives `leaves` and `throughAt` from them).

To tell, huginn checks out the head and the merge base into temporary
clones that borrow the repository's objects, and runs capslock on the
packages declaring what changed, both at once. That takes a while, from
ten seconds on a small module up to minutes on a large one: capslock loads
and type-checks the packages with everything they import. Run it with
`-caps=false` to skip it; without capslock on `PATH`, huginn says so and
reviews without it. When capslock cannot load the merge base, nothing is
marked new; when it cannot load the head, the review says so and lists no
such paths.

capslock's call graph is generous where functions are passed as values: an
iterator's yield function seems to call every function of its type, and
`err.Error()` every `Error` method, so a function parsing strings appears
to reach the network. huginn drops a path where it steps into a function
only its own package can name (a function literal, an unexported function,
a method of an unexported type) without having been in that package,
which would have handed the function over, and where it steps into an
`Error` or `String` method, or into any method the standard library calls,
of a package it has not been in. On huginn's own packages that leaves
about a third of capslock's paths out of the process, and those are real:
git commands, `net.Listen`, `http.Error`, `os.Stat`. capslock reports one path
per capability, the shortest, so a capability whose shortest path was
dropped is missed even when a longer, real one exists.

#### What the tests say

A change to what a function does that comes without a change to a test is
one nobody wrote a test for. So each function or method the merge request
adds or edits, on a *Look here first* item, says what the tests say of it:
how many test functions call it at the head, how many of those the merge
request adds or edits, and whether it touches any test in the function's
directory. This needs no history and no flag.

```
Look here first
  [edit] billing.Refund  billing/billing.go:21
      1 new path: if cents < 0
      +3 stmts · cyclomatic 3 → 4 · called by web.Serve · 2 in tests
      tests: gains branches, but none of the 2 tests calling it changed
  [edit] billing.Charge  billing/billing.go:3
      1 new path: if cents < 0
      +3 stmts · cyclomatic 3 → 4 · called by web.Serve · 3 in tests
      tests: 1 of the 3 tests calling it changed with it
```

| the tests say | the item says | adds to the factor |
| --- | --- | --- |
| no test calls it, and the merge request touches no test in its directory | `no test calls it, and no test of its package changed` | 0.3 |
| no test calls it, tests in its directory changed, and it is new or gains branches | `no test calls it directly` | 0.15 |
| tests call it, none of them changed, and its cyclomatic complexity went up | `gains branches, but none of the 2 tests calling it changed` | 0.2 |
| some of the tests calling it changed | `1 of the 3 tests calling it changed with it` | nothing |

Everything else says nothing: an edit that adds no branch and whose tests
still pass unchanged is what tests are for, and a helper no test calls by
name is usually covered through its callers when tests nearby changed.
The factor multiplies the item's weight among the items of its kind, as
the history's does, and the two add up: 1.3 from the tests and 1.2 from
the history make 1.5. The evidence is about direct calls only: huginn does
not run the tests or follow them through other functions, so `no test
calls it directly` is a pointer to check, not a finding. Types, variables,
constants and deletions have no such line. With folders, tests the merge
request changes outside them still count. `-format json` has the counts
under each item's `Evidence`: `Calling`, `Changed`, `Nearby`, `Factor` and
`Note` (`evidence`, in lower camel case, in `/api/review`).

#### What the history says

The size of an edit and its reach come from the change itself. The
repository's history knows two more things about a symbol the change
edits, and with `-history` the review reads them:

- **Fix-proneness**: how many of the commits that edited the symbol
  before were bug fixes or reverts, read from their messages as the
  health page reads them. A symbol that keeps getting fixed is more likely
  to be wrong again.
- **Author familiarity**: how much of the symbol the merge request's
  authors know, as the [silos](#huginn-silos) model has it: the share they hold
  of everyone's knowledge of it, which an edit earns and time fades.
  It also tells whether those who do know it have left, not having
  committed for half a year when the merge request was written.

```
$ huginn review -history -base master -head feature
indexed 412 commits up to the merge base in 61ms (412 commits cached, 0 walked)
…
Look here first
  [edit] billing.Charge  billing/billing.go:3
      1 new path: if cents < 0
      +5 stmts · cyclomatic 3 → 4 · called by web.Serve
      history: 3 of its 7 edits were fixes
  [edit] billing.Refund  billing/billing.go:21
      paths unchanged
      +6 stmts · called by web.Serve
      history: first edit here by its author
```

The history is read as it was before the merge request: only commits up
to the merge base count, so a fix among the merge request's own commits
does not make its symbols fix-prone, and its authors, those of its
commits other than merges, do not know a symbol from the change under
review. Who has left is the one exception: it is judged as of the merge
request's latest commit, so someone who stopped at the merge base but
still commits to the target, or to the merge request, has not left. A
symbol the history does not know, new code, and a review without
`-history` get no such line and keep their place.

The history moves an item only among the items of its kind, by
multiplying the weight that ranks them, size times reach, by a factor
between 1 and 2.025, so a much larger edit still ranks higher:

| the history says | the item says | adds to the factor |
| --- | --- | --- |
| at least 2 fixes, and at least a quarter of its edits | `3 of its 7 edits were fixes` | half the share of fixes: 0.125 to 0.5 |
| none of the authors edited the symbol before, though they edited another the change edits | `first edit here by its author` | 0.125 |
| otherwise, the authors hold under 20% of the knowledge of it | `its author knows 12% of it` | 0.0625 |
| people who have left hold over half of the knowledge of it | `who knows it has left` | 0.2 |
| a symbol the merge request does not touch changed in at least 3 of this one's edits of the last year, and at least 60% of them | `usually changes with web.focusJSON (4 of its 5 edits), untouched here` | 0.2 |

One fix says little, so it says nothing. That a symbol was often fixed is
a fact about the code, and that its author is new to it one about who the
index saw, so a first edit weighs what the weakest fix-proneness that
counts does: the 3 fixes in 7 edits above add 0.21, and rank above a
first edit of the same size and reach. Breaking API changes are not
ordered by weight, so the history is shown on them without moving them.

A first edit is noted on an item only when it tells the items apart: when
the authors edited some of the symbols before and not others. When every
edit of a symbol the history knows is their first, the note would be the
same on each and rank none, so no item has it or moves by it, and the
review says it once, at the top of *Look here first*. Most often the
authors wrote none of the indexed commits, as on a repository that merges
pull requests with merge commits, where the index, following first
parents, sees only who merged:

```
Look here first
  history: the merge request's author wrote none of the indexed commits before it, which follow first parents: every edit is a first edit, so that is not noted on each item and ranks none
  [edit] billing.Charge  billing/billing.go:3
```

An author the index does know, but who edited none of these symbols
before, gets `the merge request's author edited none of these symbols
before: …` instead. What the other lines say, the fixes and who has left,
is still said on each item.

The last row is the missing co-change: two symbols that were edited in
the same commits again and again, a type and what encodes it, a text
report and its markdown twin, are usually edited together for a reason,
and a merge request that edits one and leaves the other alone may have
forgotten it. Up to three such symbols are named, those that changed with
the item's most often first. Only edits count, not the commit that added
both, and commits editing more than 40 symbols are left out, as for the
change coupling of a type's methods. What the merge request touches is
read from its whole diff, so with folders a symbol it edits outside them
is not missing. Since the index follows first parents, on a repository
that merges with merge commits "the same commit" is the same pull
request.

`-format json` gives each item's counts under `History`: `Edits` and
`Fixes`, `Known` (whether the history tells who knows the symbol),
`Familiarity` and `Departed` (shares from 0 to 1), `FirstEdit`, `Factor`
and `Notes`, also for a symbol whose history moves nothing (its `Notes`
are then `[]`), and under `Missing`, when there are any, the symbols it
usually changes with: `Name`, `Path`, `Line`, and `Together` of its
`Edits` (`missing` in `/api/review`, always a list); an item
without a history has no such field (`/api/review` has them in lower
camel case under `history`). `FirstEdit` is true of an item also when the
review says it once: that line is under `HistoryNote` at the top level
(`historyNote` in `/api/review`), absent when there is none.

`-history` indexes the commits up to the merge base, first parents only,
as [`huginn symbols`](#huginn-symbols) indexes a branch, and keeps what it walks in
the same cache under `.git/huginn`. The first run walks the whole history,
which takes a while on a large repository, and a CI job usually starts
without the cache, so it is off unless asked for. Since the index follows
first parents, a branch merged with a merge commit counts as one edit by
whoever merged it, with the pull request's title as its message; with
squash or rebase merges every commit counts as its author's.

`-format markdown` writes the same report for a merge request comment,
with the changes and files folded away; `-format json` writes it for other
tools. In a GitLab merge request pipeline, a job like this one posts it on
the merge request. It needs an image with Go, git and `glab`, and a token
that may comment, here in `GITLAB_TOKEN`; `GIT_DEPTH: 0` fetches enough
history to reach the merge base, and capslock, installed alongside huginn,
traces what reaches outside the process.

```yaml
huginn-review:
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  variables:
    GIT_DEPTH: 0
  script:
    - git clone --depth 1 https://github.com/LukasSelin/huginn.git /tmp/huginn
    - (cd /tmp/huginn && go install ./cmd/huginn)
    - go install github.com/google/capslock/cmd/capslock@latest
    - huginn review -format markdown services/billing > review.md
    - glab mr note "$CI_MERGE_REQUEST_IID" --message "$(cat review.md)"
```

`huginn serve` has the same review as a page, at `/review`, with two views the report has no text form of: the *Functions* parts and the *Layers* below, which are in the JSON the page reads (`/api/review`) but not in `huginn review`'s output. Pick the
merge request's branch, the branch it goes into and any folders (each
field suggests what the repository has), and the page reviews it without
waiting for the history to be indexed. What it reviews is kept in the
address, as `/review?head=feature&path=services/billing`, so a review can be
shared or bookmarked.

The page opens on a checklist: everything the merge request changes, split
into one part for each package it touches and one for the files that are
not Go, so that a reviewer who has been through it has seen the whole
change. On the left is a map of the codebase in its layers, every package
on it and the parts numbered in the order to check them, the bottom layer
first, so that each part uses only what was checked before it. On the right
is the part being checked: what the package is for, up to four changes to
read first, the imports it starts, then the rest of its changes, the lines
changed outside declarations and its tests. The changes to read first are
those *Look here first* of the report ranks highest in that package, then
new functions no test calls. Each has its comment, what the tests say of it
(see [What the tests say](#what-the-tests-say)), whom it reaches, its code
when asked for, and, once the history is indexed, what the history says of
it (see [What the history says](#what-the-history-says)). *Raise* turns a
change into a question for its author. When every part is checked, the page
lists the questions, to copy into the merge request, and what the approval
rests on: which changed functions no test calls, how much of the code was
opened, and what huginn does not know, such as whether CI passed. What was
checked, opened and raised is kept in the browser for the commits
reviewed; a new commit starts over.

With capslock on `PATH` when `huginn serve` starts (and without
`-caps=false`), the page shows the review at once and then traces what
reaches outside the process, adding what capslock finds after the changes
each part already showed. A part checked before that is to be checked again
if code in it reaches outside. What it traced is kept, so a merge base many
reviews share is traced once.

*Everything behind it*, folded away under the checklist, has the key
numbers, counting production code, and the lists the parts lead to. First,
a diagram lays the packages out
in three columns: in the middle what changed (with folders, the packages in
them), on the left the packages that call into it, and on the right those
it uses. Its lines are the calls into what changed, weighted by call sites,
and the imports and references the merge request starts and stops; point
at a package to trace its lines, and pick it to narrow the callers,
relations and changes listed below to the ones that involve it. Switched
to *Functions*, it reads the change function by function, at three levels,
since a change of a few hundred lines touches too many functions to read
as one graph. The review splits the functions and methods it adds, edits
and removes into *parts* to read one at a time: the functions of one
package that call one another, when there are at least three; the rest,
grouped by the calls among them, join the one part they are linked to, or
make a part of their own; and those linked to no other changed function
are loose. The calls are those the merge request starts, stops and keeps,
its own package included, and those into what it changed. The whole
change shows the parts around a ring, a chord as wide as the calls between
two of them, beside the calls between packages and a card for each part
in reading order: a part before the parts it calls. A part shows its
functions around a ring, the rest of the change folded into single nodes,
and as a matrix whose rows are its call tree, indented by who calls whom,
so every call points down the list. A function shows every call into it
and out of it, grouped by where it goes, the chains reaching it from
unchanged code, and its flow; *Connections* on any changed function in
the list below opens it there, and Escape goes up a level. Switched to
*Layers*, it places the packages the change touches on the layers of the
whole codebase, as the layers page stacks them: each package a layer above
everything it imports, worked out from the whole tree at the merge base
and at the head, without the history index. Every layer has a row saying
how many packages of the codebase it holds, and only the packages the
change touches sit on them: those it changes, those at either end of an
import it starts or stops, and those it moves to another layer, which say
the layer they come from. The imports between them are drawn, those it
starts and stops coloured. The callers list production code unless asked
for the tests too. The changes
show the edits of existing code in full, a changed type by its members and
whose code each breaks, a changed function by what it does to its paths;
the new code, by file, and the changes to tests are folded away, each new
function opening on its flow. The types it touches and the files come
last.

#### Paths through a function

So that an edit can be read without reading the body, the review reduces
each production function the merge request edits or adds to its *flow*:
its decisions (`if`, `else`, `switch`, `case`, `select`), loops, ways out
(`return`, `panic`, `os.Exit`, `log.Fatal`), jumps, closures, and the
straight-line code that crosses a boundary (a call into an I/O package, a
write to a field of the receiver, `go`, `defer`, a channel send, an error
taken from a call, a result dropped with `_`). Everything else is left
out. A decision whose body is a single way out or jump is one step:
`if err != nil → return err`. The flows on either side of an edit are
compared, and the edit gets a verdict, the first of these that holds:

- *paths unchanged*, with the calls it starts and stops making: what
  changed is straight-line code;
- *extracted into* the functions it now calls, when most of the steps it
  drops are found in functions the merge request adds, with how many moved
  as they were, moved edited, or do not reappear;
- *same paths*, when every step is still there, some edited or moved under
  another decision;
- the new and removed paths, ways out changed, steps edited, effects and
  closures, otherwise.

Steps are compared by key, not as written: the receiver is the same
whatever its name, and `switch t.kind { case a: }` is the same as
`switch { case t.kind == a: }`. A removed step next to an added one that
shares half its words is one edited step. Under the verdict come the
changed steps, a flow of more than 12 cut into hunks with a step around
each change and the decisions enclosing it, and, when one changed, the
ways out with the decisions each is reached under. A new function says how
many conditions it tests and how many ways out it has, and its flow is
its outline. Like the rest of huginn, flows are syntactic: closures' ways
out leave the closure, not the function, and calls are matched by name.

#### Affinity matrix of the types it touches

For each struct type the merge request touches (methods or definition, at
least three methods, the twelve largest), the review reads the type's
affinity matrix, the technique for finding the seams in a God object, on
either side of the change, and says first what the change does to it. The
page shows the whole reading, folded away under what the change does, since
it is for planning a split rather than reviewing the change; warnings also
go to *Look here first*. `huginn review` prints what the change does
and where to start.

- **The matrix.** A row per method, private ones too, and a column per
  field, injected dependencies included; each cell is R where the method
  reads the field and W where it writes it (assigned, `++`/`--`, address
  taken, `delete`/`clear`, directly or through an index or a field of it),
  and a last column lists the methods each calls.
- **Column types**, guessed from names, types and writes, each with where
  it ends up: *entity state* (written by methods; stays with the core
  entity), *policy or config* (only read; a stateless policy or service),
  *collaborator* (an I/O handle or service; the adapter that uses it),
  *infrastructure* (logging, metrics; each new type gets its own) and
  *temporary* (written and read only within one operation; a method object
  for it).
- **Hubs** are columns more than half the rows use, once at least five rows
  use fields; they and infrastructure are set aside, and rows and columns
  are reordered so each **block** sits on the diagonal. Writes and uses of
  policy, collaborators and temporaries join a row to a block; reads of
  another block's entity state are cheap and do not, and neither do calls
  into rows placed only by reads. Each block is a candidate type, named by
  where its columns end up: entity state, an adapter, a policy or a method
  object. Rows using only hubs are the core.
- **Patterns.** *Bridge rows* mark no field and only call other methods:
  orchestration for a coordinator. A row whose columns fall into separate
  blocks once it is removed *spans blocks*: split it with Extract Method
  first. A column of entity state whose writers fall into separate blocks,
  each with columns of its own, once it is removed is *written from two
  blocks*: ownership follows writes, so one block should own it. Rows
  marking nothing are free functions, and columns read only through
  getters show code outside the type doing its work.
- **LCOM4** is given on the raw type, where hubs and orchestration usually
  make it 1, and with hubs, infrastructure and bridge rows removed.
- **Callers × public methods.** The packages calling the exported methods,
  grouped into roles by the methods they share (methods most callers use
  set aside), each with the blocks its methods fall in: one block means the
  callers split as the fields do; several make it a use case for a facade.
  Public methods no caller uses are listed, leaving out those an interface
  in the repository declares, since calls through interfaces are not seen.
- **Naming pass.** Words several members share, and fields that look like
  mode flags or states.
- **Change coupling**, once `serve` has indexed the history: pairs of methods
  changed together in at least two commits and in half the changes of the
  one changed less, over the last year, leaving out commits that change
  more than 40 symbols.
- **Combining the signals.** Each block is checked against the callers (a
  role using only it agrees), the history (methods changing together across
  blocks disagree: a missing concept, a misplaced boundary, or a rule
  written twice) and the names (a word most of its members share agrees; a
  word spanning blocks says rename first), and the block to **start with**
  is the one that owns its writes and changes most often, entity state
  last.

What the change does is put as notes, warnings first: blocks it joins,
rows it makes span blocks, columns it makes written from two blocks; then
new hubs, new columns and rows and where they go, and new public methods
nothing calls.

## Architecture

```
git log / cat-file ──► internal/git ──► internal/ast ──► internal/lineage ──► internal/web
   (git CLI)           walk commits     ParseSource,      stable IDs           HTTP UI + JSON
                                        Diff              ▲   │
                                                          │   ▼
                                                   .git/huginn cache
                       internal/git ──► internal/ast ──► internal/semdiff ──► huginn semdiff, review
                       Diff, DiffRange,                  callers, blast radius,
                       Tree                              relations
```

- **internal/git** runs one `git log --raw --numstat -z` process that streams
  commit metadata and changed paths, and one long-lived `git cat-file --batch`
  that serves blob contents. Each commit is diffed against its first parent.
  Blobs parsed for one commit are reused for the next, so along a linear
  history most files are read and parsed once. `Repo.Diff` and `Repo.Tree`
  give a single commit's file pairs and a whole tree for `semdiff`;
  `Repo.DiffRange` gives the file pairs between any two commits, such as a
  merge request's merge base and head, for `review`, with their contents.
- **internal/ast** turns a Go file into symbols with `ParseSource`: kind,
  qualified name, canonical signature, line span, statement count, cyclomatic
  complexity, a body hash that ignores formatting and comments, and the
  symbols each body refers to. `Diff` matches the symbols of two revisions by
  name first, then by body similarity, to find renames and moves. `Flows`
  reduces each function of a file to its decisions, loops, ways out and
  boundary crossings, for the review; symbols do not carry them, so the
  index cache is unchanged.
- **internal/lineage** applies those per-commit changes oldest first and hands
  each declaration a stable ID when it first appears, carrying it across
  renames, moves and edits. `Build` walks first-parent history; with a
  `Cache`, it only walks commits it has not seen before (see below).
- **internal/web** serves the timeline UI (embedded static files) and its
  JSON API from an in-memory index built once at startup.
- **internal/semdiff** reports one commit, or a merge request's whole
  range: changed symbols, the callers of each across the tree at the head,
  the blast radius, and the relations between packages it starts and stops,
  optionally limited to a scope of folders. The tree before the change is
  the tree after it with the changed files' old sides put back, so only
  one tree is read. **internal/review** finds a merge request's target and
  merge base and builds that report over its range, for `huginn review` and
  the review page, with the affinity matrix of each struct type it touches,
  which **internal/cohesion** reads from the symbols' field reads and writes
  and receiver calls. For the review page it also splits the changed
  functions into *parts* (`parts.go`) and places the packages the change
  touches on the layers of the whole codebase (`layers.go`); `huginn review`
  does not print these. With an indexed history it reads, for each symbol
  the change edits, how often it was fixed before the merge base and how
  much of it the merge request's authors know, and which symbols it
  usually changed with that the change leaves alone (`history.go`), from
  **internal/health**'s reading of commit messages and the knowledge
  model. Whether tests changed with a function is read from the diff and
  the callers alone (`evidence.go`).
  The lines each item changes are compared declaration by declaration
  (`diff.go`), and those to read first are picked over the whole list
  (`first.go`).
- **internal/knowledge** is the knowledge model: each author's decayed weight
  in each live symbol, and who counts as departed. The journey rolls it up
  per package frame by frame; **internal/silos** reads it at the last
  revision, resolves callers among the live symbols with semdiff's index
  (the module path inferred by **internal/modpath**, as the journey does),
  and ranks silos, departures and cross-knowledge coupling. Both resolve
  callers over the history's live tree (`History.LiveFiles`), and count
  changes made together with **internal/cochange**.
- **internal/affinity** analyzes one type at the last revision: its
  methods' field references, now told apart into reads and writes by
  internal/ast, clustered into blocks; its methods' co-changes from the
  lineage; and its callers, from semdiff's index over the live tree (with
  method values, `Index.ValueUses`).
- **internal/branches** compares the unmerged branches two by two: each
  one's changes since its merge base, matched by symbol, and what each
  starts to refer to, from semdiff's index over the packages it touches.
  Symbols only carry the references of function bodies; those in signatures,
  type definitions and initializers it reads with `ast.OutsideBodies`, so
  the index cache and the other reports' caller counts are unaffected.

The packages are stacked in layers, and depguard rules in `.golangci.yml`
keep them that way: foundation (`ast`, `git`, `modpath`), history
(`lineage`, `knowledge`, `codemap`), analyses (`journey`, `health`, `cohesion`,
`semdiff`), reports (`story`, `silos`, `review`, `affinity`,
`branches`), then `web` and `cmd/huginn`. A
package may import the layers below its own; analyses don't import each
other, and neither do reports. Only test files may import
`internal/gittest`. CI runs `golangci-lint run`, which fails on an import
that breaks these rules; a new package needs a layer in `.golangci.yml`
before others can import it.

Side effects stay in place the same way: only `internal/git` runs programs
(`os/exec`), and only `web` and `cmd/huginn` use the network. Outside
`cmd/huginn` and tests, code doesn't exit, print to stdout or make a root
context; it takes a `context.Context` and an `io.Writer` from its caller.

Functions have a complexity budget, and packages a direction. golangci-lint
holds each function to a cognitive complexity of 20 (`gocognit`) and a
cyclomatic complexity of 15 (`gocyclo`); one over either is split into steps,
which can stay in the same package as unexported helpers. Package size is
not a limit. In Go the package is what hides an implementation, so splitting
one along a count rather than a seam exports what was private and adds import
edges, and the standard library has packages of several hundred functions.
Instead, when a package past 80 functions and methods grows, the question is
whether the new code is still that package's job.

When Claude Code works in this repository, a hook (`.claude/hooks/limits.sh`)
runs after each edit to a Go file. It sends Claude back to split a function
over the complexity budget, which CI would fail, and asks the package
question when a package past 80 grows beyond its size at `HEAD`, without
undoing the edit.

### Index cache

`symbols` and `serve` store each walked commit's symbol changes in
`.git/huginn/revisions.gob` (in the main repository's git directory, shared by
all worktrees), keyed by commit hash. On the next start huginn lists the
commits to index with `git rev-list`, reads the ones it already has, and walks
only the rest, so a restart after a few new commits walks just those. A commit's
changes depend only on the commit, so the cache stays valid when branches move
or when `-branch` changes; entries are never evicted. Pass `-no-cache` to walk
everything afresh, or delete `.git/huginn` to reset it.

The file starts with a format version. A cache from another version, or one
that cannot be decoded, is discarded and rebuilt. The version must be bumped
whenever `internal/ast` or `internal/git` would produce different changes for
the same commit.

Cold versus warm start, measured on Windows 11 with `huginn symbols main`:

| Repository | First-parent commits | Cold (`-no-cache`) | Warm | Cache file |
| --- | --- | --- | --- | --- |
| huginn | 4 | 120–180 ms | 40–50 ms | 72 KB |
| a 150-commit Go service | 150 | 2.0–3.0 s | 70–90 ms | 2.0 MB |

A warm start is dominated by starting git (`rev-parse`, `rev-list`) and
decoding the cache; its cost grows with the number of changes, not with the
size of the files they touched.

## Known limitations

- **Go only.** Other files count toward a commit's line totals but have no
  symbols.
- **Method calls are resolved by receiver name only.** References are
  collected per file without type checking. A call on the enclosing method's
  receiver (`ix.walk()` in `(*Indexer).Walk`) resolves to that receiver type,
  but `x.Name()` on any other value matches every method called `Name` in the
  tree. `semdiff` marks such callers `(approx.)`; `silos` counts them at half
  weight in fan-in and says how many there are.
- **First-parent history.** Lineage follows one line of history: a merge
  counts as one commit, diffed against its first parent, so the changes of a
  merged branch are attributed to the merge commit, its author and its date.
  Commits on the merged branch do not appear in a symbol's timeline.
- **`branches` finds implementations by name.** A type implements an
  interface when it declares its methods itself and its package is, or
  imports, the interface's. One that never imports it, or that gets methods
  from an embedded field, is missed; one that only happens to have the same
  methods is reported. A squash-merged branch still counts for the symbols
  the base has changed again since.
- **Affinity is syntactic too.** Writes are seen in assignments, `++`,
  `&x.f`, sends, `delete`, `clear` and `close`, and through methods only
  for atomic, `sync.Map`, `bytes.Buffer` and `strings.Builder` fields;
  `&x.f` counts as a write. Aliases (`p := s.items; p[0] = v`) and
  `*s = T{}` are not followed, uses of other values of the type are not
  attributed to it, and promoted members only when the type embeds one
  field or a mutex. Classes are heuristics: a field read through a pointer
  is a collaborator, a field written only by one method and the methods it
  calls a temporary. Callers outside the receiver are matched by method
  name, from files that import the type's package or name it in a
  signature; interfaces a method may implement are matched by name only.
  Declaration groups and lines are those of the type's last semantic
  change, since a blank line alone changes nothing.
