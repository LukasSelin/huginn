'use strict';

// The checklist of a review: everything the merge request changes, split into
// one part for each package it touches and one for the other files, as
// review.Checklist has it. A map of the whole codebase in its layers shows
// where the parts are and which are checked; beside it is the part being
// checked, and at the end what the approval rests on.
//
// Where the reader is, state.checks, is kept in this browser by the commits
// reviewed, so a review can be left and come back to.

const CHECKS_KEY = 'huginn.checks';
const CHECKS_KEPT = 20;    // reviews remembered before the oldest is forgotten
const MAP_WHOLE = 60;      // packages up to which the map shows the untouched ones unasked
const DOC_SHOWN = 260;     // letters of a comment before it is cut
const FILES_PART = 'files'; // the id of the part of files no package covers

const checksNarrow = () => window.innerWidth <= 860;
const mapName = (pkg) => short(pkg).replace(/^internal\//, '');
const firstSentence = (doc) => doc.split('\n\n')[0].replace(/\n/g, ' ').split(/(?<=\.)\s/)[0];

// --- The parts and where the reader is ----------------------------------------

// checkParts returns the parts in the order to check them: the packages from
// the bottom layer up, then the other files.
function checkParts() {
  const cl = state.rv.checklist;
  const parts = cl.packages.map((p) => ({ id: p.package, ...p }));
  if (cl.files.length) parts.push({ id: FILES_PART, files: cl.files });
  return parts;
}

// The key of something to raise or open. It outlives the page, so it names
// the thing rather than say where it is in a list.
const changeKey = (i) => {
  const c = state.rv.changes[i];
  return `c:${c.path}:${c.line}:${c.name}`;
};
const fileKey = (f) => `f:${f.path}`;
const noteKey = (i) => `n:${state.rv.focus[i].kind}:${state.rv.focus[i].name}`;

function keysOf(p) {
  if (p.files) return p.files.map(fileKey);
  return [...p.first, ...p.rest, ...p.tests].map(changeKey).concat(p.notes.map(noteKey), p.outside.map(fileKey));
}

function reviewId() {
  const rv = state.rv;
  return [rv.headHash, rv.mergeBase, ...rv.scope].join(' ');
}

function savedChecks() {
  try { return JSON.parse(localStorage.getItem(CHECKS_KEY)) || {}; } catch { return {}; }
}

// openChecks starts checking the review on show, from where the reader left
// it if they were here before.
function openChecks() {
  const was = savedChecks()[reviewId()] || {}, parts = checkParts();
  state.checks = {
    ok: new Map((was.ok || []).filter(([id]) => parts.some((p) => p.id === id))), // the parts checked, by id: whether the trace was in
    raised: new Map(was.raised || []), // by key: what it is about, where, and the question
    seen: new Set(was.seen || []),     // the keys of the code opened so far
    open: new Set(),                   // of the code and comments open now
    lists: new Set(),                  // the parts whose further changes are listed
    again: new Set(),                  // the parts the trace found more in after they were checked
    whole: null,                       // whether the map shows the untouched packages, once asked
    narrow: checksNarrow(),
  };
  for (const p of parts) {
    // A part with one change has nothing to choose between.
    if (!p.files && p.first.length + p.rest.length === 1) state.checks.open.add(changeKey([...p.first, ...p.rest][0]));
  }
  state.checks.at = parts.some((p) => p.id === was.at) ? was.at : nextPart(parts);
}

const nextPart = (parts) => (parts.find((p) => !state.checks.ok.has(p.id)) || { id: null }).id;

function saveChecks() {
  const c = state.checks, all = savedChecks();
  all[reviewId()] = { time: Date.now(), at: c.at, ok: [...c.ok], raised: [...c.raised], seen: [...c.seen] };
  const kept = Object.entries(all).sort((a, b) => b[1].time - a[1].time).slice(0, CHECKS_KEPT);
  try { localStorage.setItem(CHECKS_KEY, JSON.stringify(Object.fromEntries(kept))); } catch { /* it lasts as long as the page */ }
}

// mergeTrace puts into cl, the checklist on show, what rv, the same review
// traced, adds to it. What each part opens with stays and what the trace
// ranks first comes after it. A part checked before the trace is to be
// checked again if something in it reaches outside the process.
function mergeTrace(cl, rv) {
  const c = state.checks;
  const reaching = new Set(rv.focus.filter((f) => f.kind === 'external' && f.change >= 0).map((f) => f.change));
  rv.checklist.packages.forEach((now, i) => {
    const p = cl.packages[i];
    const first = [...p.first, ...now.first.filter((x) => !p.first.includes(x))];
    const rest = [...now.first, ...now.rest].filter((x) => !first.includes(x)).sort((a, b) => a - b);
    cl.packages[i] = { ...now, first, rest };
    if (c.ok.get(p.package) !== false) return;
    if ([...first, ...rest].some((x) => reaching.has(x))) {
      c.ok.delete(p.package);
      c.again.add(p.package);
      c.at ??= p.package;
    } else {
      c.ok.set(p.package, true);
    }
  });
  if (rv.traced) saveChecks();
}

// --- Drawing --------------------------------------------------------------------

// checklist draws the map and the part being checked, keeping the keyboard
// where it was.
function checklist() {
  const c = state.checks, parts = checkParts(), box = $('check');
  c.narrow = checksNarrow();
  if (!parts.length) {
    box.replaceChildren(h('h1', {}, 'Nothing to check'), h('p', { class: 'muted' }, 'No file differs from the merge base here.'));
    return;
  }
  const focused = box.contains(document.activeElement) ? document.activeElement : null;
  const key = focused && focused.dataset.focus, sel = focused && focused.selectionStart;
  const scrolled = box.querySelector('.ck-left')?.scrollTop || 0;
  const cur = parts.find((p) => p.id === c.at);
  if (cur) for (const k of keysOf(cur)) if (c.open.has(k)) c.seen.add(k);

  const left = h('div', { class: 'ck-left' },
    h('h1', { role: 'status' }, checksTitle(parts)), traceNote(),
    state.rv.historyNote ? h('div', { class: 'look-history calm small' }, h('span', { class: 'tag' }, 'history'), state.rv.historyNote) : null,
    checkMap(parts));
  box.replaceChildren(left, cur ? partPanel(parts, cur) : checksSummary(parts));
  left.scrollTop = scrolled;
  const again = key && [...box.querySelectorAll('[data-focus]')].find((el) => el.dataset.focus === key);
  if (again) {
    again.focus({ preventScroll: true });
    if (sel != null && again.setSelectionRange) again.setSelectionRange(sel, sel);
  }
}

function checksTitle(parts) {
  const c = state.checks, left = parts.filter((p) => !c.ok.has(p.id)).length;
  if (left === parts.length) return `${plural(left, 'part')} to check before you approve`;
  if (left) return `${left} of ${parts.length} parts left to check`;
  return c.raised.size ? `${plural(c.raised.size, 'question')} to settle` : 'Every part is checked';
}

// traceNote says whether capslock is still tracing what the change reaches,
// or why it did not.
function traceNote() {
  if (state.tracing) {
    return h('div', { class: 'look-tracing muted small' }, h('span', { class: 'spin', 'aria-hidden': 'true' }),
      'Tracing with capslock which changes reach the network, files or other programs…');
  }
  if (state.traceError) return h('div', { class: 'look-error small' }, `Could not trace with capslock: ${state.traceError}`);
  if (state.rv.traceable) return null;
  return h('div', { class: 'muted small' }, 'To see which changes reach the network, files or other programs, install capslock (',
    h('code', {}, 'go install github.com/google/capslock/cmd/capslock@latest'), ') and restart huginn serve.');
}

// goTo opens a part, or the summary for null, at its start.
function goTo(id) {
  state.checks.at = id;
  saveChecks();
  checklist();
  const panel = $('check').querySelector('.ck-panel');
  if (checksNarrow()) panel.scrollIntoView();
  else if ($('check').getBoundingClientRect().top < 0) $('check').scrollIntoView();
  panel.querySelector('h2').focus({ preventScroll: true });
}

function toggleIn(set, key) {
  if (!set.delete(key)) set.add(key);
  checklist();
  saveChecks();
}

const raisedIn = (p) => keysOf(p).filter((k) => state.checks.raised.has(k)).length;

// checkMap draws every package on its layer, the highest on top, those the
// change touches as buttons with their number, and a row for other files.
function checkMap(parts) {
  const c = state.checks, stack = state.rv.checklist.stack;
  const at = new Map(parts.map((p, i) => [p.id, i]));
  const others = stack.filter((s) => !at.has(s.package)).length;
  const whole = c.whole ?? (!c.narrow && stack.length <= MAP_WHOLE);
  const button = (id, label, name) => {
    const p = parts[at.get(id)], ok = c.ok.has(id), raised = raisedIn(p);
    const said = [`part ${at.get(id) + 1}`, ok ? 'checked' : 'not checked yet', raised ? plural(raised, 'question') : ''].filter(Boolean).join(', ');
    return h('button', {
      type: 'button', class: `ck-pkg${ok ? ' ok' : ''}${raised ? ' raised' : ''}${c.at === id ? ' cur' : ''}`,
      title: name, 'aria-label': `${label}, ${said}`, 'aria-current': c.at === id ? 'step' : null, 'data-focus': `map:${id}`, onclick: () => goTo(id),
    }, h('span', { class: 'ck-no' }, raised ? '!' : ok ? '✓' : at.get(id) + 1), label);
  };
  const rows = [];
  for (const [, ps] of groupBy(stack, (s) => s.layer)) {
    const shown = whole ? ps : ps.filter((s) => at.has(s.package));
    if (!shown.length) continue;
    rows.push(h('li', { class: 'ck-layer' }, shown.map((s) => (at.has(s.package)
      ? button(s.package, mapName(s.package), s.package)
      : h('span', { class: 'ck-pkg off', title: s.package }, mapName(s.package))))));
  }
  if (at.has(FILES_PART)) rows.push(h('li', { class: 'ck-layer files' }, button(FILES_PART, filesLabel(parts[at.get(FILES_PART)].files), null)));
  return [
    h('ol', { class: 'ck-map', 'aria-label': 'The packages in layers, the highest first' }, rows),
    h('p', { class: 'ck-key' }, at.size > 1 && stack.length ? 'Start at the bottom: each part uses only the ones below it. ' : null,
      others ? h('button', {
        type: 'button', class: 'ck-link in', 'data-focus': 'whole', onclick: () => { c.whole = !whole; checklist(); },
      }, whole ? 'Show only what this changes' : `Show the ${plural(others, 'package')} it leaves alone`) : null),
  ];
}

const isGo = (f) => f.path.endsWith('.go');
const filesLabel = (fs) => (fs.some(isGo) ? plural(fs.length, 'other file') : `${plural(fs.length, 'file')} not Go`);

// partPanel is one part: what the package is for, what to read first in it,
// everything else that changed there, and the button that checks it off.
function partPanel(parts, p) {
  const c = state.checks, i = parts.indexOf(p), ok = c.ok.has(p.id), raised = raisedIn(p);
  const after = parts.slice(i + 1).concat(parts.slice(0, i)).find((x) => !c.ok.has(x.id));
  const lead = ok ? 'Next' : raised ? 'Checked, next' : 'Looks right, next';
  const name = after && (after.files ? filesLabel(after.files) : mapName(after.id));
  const label = after ? `${lead}: ${name}` : ok ? 'See the summary' : raised ? 'Checked, finish' : 'Looks right, finish';
  return h('section', { class: 'ck-panel', 'aria-label': 'The part to check' },
    h('p', { class: 'muted' }, `Part ${i + 1} of ${parts.length}`, ok ? h('span', { class: 'ck-ok' }, ' · checked') : null),
    h('h2', { tabindex: -1 }, p.files ? (p.files.some(isGo) ? 'Other files' : 'Files that are not Go') : short(p.package)),
    c.again.has(p.id) ? h('p', { class: 'look-error' }, 'You checked this before the trace was in. It found code here that reaches outside the process.') : null,
    h('p', { class: 'ck-lead' }, p.files ? 'huginn cannot judge these, so it shows them as they are.' : packageLead(p)),
    p.files ? h('ul', { class: 'ck-list' }, p.files.map(fileItem)) : packageBody(p),
    h('div', { class: 'ck-foot' },
      ok ? h('button', { type: 'button', class: 'btn', 'data-focus': 'undo', onclick: () => { c.ok.delete(p.id); saveChecks(); checklist(); } }, 'Not checked after all') : null,
      h('button', {
        type: 'button', class: 'btn go', 'data-focus': 'ok',
        onclick: () => {
          if (!ok) c.ok.set(p.id, !!state.rv.traced);
          c.again.delete(p.id);
          goTo(after ? after.id : null);
        },
      }, label)));
}

function packageLead(p) {
  const status = p.new ? 'New package. ' : p.gone ? 'This removes the package. ' : '';
  return status + (p.doc || (p.gone ? '' : 'No comment says what this package is for.'));
}

function packageBody(p) {
  const c = state.checks, listed = c.lists.has(p.id) || !p.first.length;
  const code = p.first.length + p.rest.length;
  return [
    code || p.outside.length ? null : h('p', { class: 'muted' }, p.tests.length ? 'Only its tests change.' : 'Nothing in it changes, but the change reaches it.'),
    h('ul', { class: 'ck-list' }, p.first.map(changeItem), p.notes.map(noteItem)),
    p.rest.length ? h('div', { class: 'ck-more' },
      p.first.length ? h('button', {
        type: 'button', class: 'ck-link', 'aria-expanded': String(listed), 'data-focus': 'rest', onclick: () => toggleIn(c.lists, p.id),
      }, listed ? 'Hide the other changes' : `${plural(p.rest.length, 'more change')} here`) : null,
      listed ? h('ul', { class: 'ck-list' }, p.rest.map((i) => changeRowItem(i))) : null) : null,
    p.outside.length ? h('div', { class: 'ck-more' }, h('h3', {}, 'Imports, comments and other lines outside declarations'),
      h('ul', { class: 'ck-list' }, p.outside.map((f) => rowItem(fileKey(f), f.path, `+${f.added} −${f.removed}`, null, () => fileCode(f), { what: f.path, where: '' })))) : null,
    p.tests.length ? h('div', { class: 'ck-more' }, h('h3', {}, 'Tests in this change'),
      h('ul', { class: 'ck-list' }, p.tests.map((i) => changeRowItem(i)))) : null,
  ];
}

// raiser is the button that raises something to ask the author, and once
// raised the question. ask is what to suggest.
function raiser(key, about, ask) {
  const c = state.checks, q = c.raised.get(key);
  return [
    h('button', {
      type: 'button', class: 'btn', 'aria-pressed': String(!!q), 'aria-label': `Raise ${about.what}`, 'data-focus': `raise:${key}`,
      onclick: () => {
        if (q) c.raised.delete(key); else c.raised.set(key, { ...about, text: ask || '' });
        saveChecks();
        checklist();
        if (q) return;
        const box = [...$('check').querySelectorAll('textarea')].find((t) => t.dataset.focus === `ask:${key}`);
        box.focus({ preventScroll: true });
        box.setSelectionRange(box.value.length, box.value.length);
      },
    }, q ? 'Raised' : 'Raise'),
    q ? h('textarea', {
      rows: 2, 'aria-label': `Your question about ${about.what}`, placeholder: 'What do you want to ask?', 'data-focus': `ask:${key}`,
      oninput: (ev) => { q.text = ev.target.value; saveChecks(); },
    }, q.text) : null,
  ];
}

const aboutChange = (c) => ({ what: c.name, where: `${c.path}:${c.line}` });
const focusOf = (i) => state.rv.focus.filter((f) => f.change === i);

// questionFor suggests what to ask of a change, from what huginn knows.
function questionFor(i) {
  const fs = focusOf(i), ev = state.rv.checklist.changes[i].evidence;
  const cap = fs.flatMap((f) => f.capabilities || []).find((x) => x.new);
  if (cap) return `This now reaches ${cap.label}. Is that intended, and what happens when it fails?`;
  if (fs.some((f) => f.kind === 'breaking')) return 'This can break the code using it. Is all of it updated?';
  if (ev && !ev.calling && state.rv.changes[i].kind !== 'deleted') return 'No test calls this directly. How do we know it works?';
  return '';
}

const CHANGE_SAYS = { added: 'New', body: 'Edited', signature: 'Signature changed', renamed: 'Renamed', moved: 'Moved', deleted: 'Removed' };

// changeItem is a change to read first: what huginn knows of it, what its
// comment says it does, and its code when asked for.
function changeItem(i) {
  const c = state.rv.changes[i], more = state.rv.checklist.changes[i], key = changeKey(i), fs = focusOf(i);
  const f = fs[0] || { evidence: more.evidence }, p = pathsOf(i), own = fs.find((x) => x.what) || { what: c.summary };
  const why = [...new Set(fs.map((x) => x.why).filter(Boolean))].join(' · ');
  return h('li', { class: 'ck-item', 'data-item': key },
    h('div', { class: 'ck-head' }, h('code', {}, c.name), raiser(key, aboutChange(c), questionFor(i))),
    h('div', { class: 'ck-facts' }, [CHANGE_SAYS[c.kind], own.what.replace(/^new \w+( · |$)/, '')].filter(Boolean).join(' · '), why ? h('span', { class: 'why' }, ` · ${why}`) : null),
    docText(key, more.doc, c),
    p ? verdictLine(p) : null,
    fs.length ? reachLine(f, c) : null,
    evidenceLine(f), historyLine(f),
    fs.flatMap((x) => (x.capabilities || []).map((cap) => capabilityLine(x, cap))),
    h('div', { class: 'ck-acts' },
      opener(key, 'the code', more.diff),
      h('button', { type: 'button', class: 'ck-link', 'data-focus': `deep:${key}`, onclick: () => showChange(i) }, 'Callers and paths')),
    state.checks.open.has(key) ? changeCode(more.diff) : null);
}

// docText is the comment on a change, cut when it is long.
function docText(key, doc, c) {
  if (!doc) return c.kind === 'deleted' ? null : h('p', { class: 'ck-doc muted' }, 'No comment in the code says what this does.');
  // A paragraph is one line, but an indented line stays its own.
  const text = doc.replace(/([^\n])\n(?=[^\s-])/g, '$1 '), whole = `doc:${key}`;
  if (text.length <= DOC_SHOWN || state.checks.open.has(whole)) return h('p', { class: 'ck-doc' }, text);
  return h('p', { class: 'ck-doc' }, text.slice(0, text.lastIndexOf(' ', DOC_SHOWN - 30)), ' … ',
    h('button', { type: 'button', class: 'ck-link in', 'data-focus': whole, onclick: () => toggleIn(state.checks.open, whole) }, 'all of it'));
}

function opener(key, what, has) {
  if (!has) return null;
  const open = state.checks.open.has(key);
  return h('button', {
    type: 'button', class: 'ck-link', 'aria-expanded': String(open), 'data-focus': `open:${key}`, onclick: () => toggleIn(state.checks.open, key),
  }, `${open ? 'Hide' : 'Show'} ${what}`);
}

const changeCode = (d) => h('div', { class: 'ck-code' }, d ? d.hunks.map(diffHunk) : h('p', { class: 'muted small' }, 'No line of its own changes.'));

function fileCode(f) {
  return h('div', { class: 'ck-code' },
    f.binary ? h('p', { class: 'muted small' }, 'A binary file.') : f.hunks.length ? f.hunks.map(diffHunk) : h('p', { class: 'muted small' }, 'No line changes, only its name or mode.'),
    f.left ? h('p', { class: 'muted small' }, `${plural(f.left, 'more changed line')} not shown. Read them in the merge request.`) : null);
}

// noteItem is something to look at in a package that is no change to a
// declaration, such as an import it starts.
function noteItem(i) {
  const f = state.rv.focus[i], key = noteKey(i), dep = f.kind === 'dependency';
  const to = dep ? f.name.split(' → ')[1] : '';
  const what = dep ? `import of ${short(to)}` : f.name;
  return h('li', { class: 'ck-item', 'data-item': key },
    h('div', { class: 'ck-head' }, dep ? h('span', {}, 'Now imports ', pkgCode(to)) : h('code', {}, f.name),
      raiser(key, { what, where: f.line ? `${f.path}:${f.line}` : f.path }, dep ? 'Why does this package need that one?' : '')),
    h('div', { class: 'ck-facts' }, f.what, f.why ? h('span', { class: 'why' }, ` · ${f.why}`) : null),
    dep ? null : reachLine(f, null));
}

function fileItem(f) {
  const key = fileKey(f), facts = [f.gone ? 'Removed' : '', f.oldPath ? `was ${f.oldPath}` : '', f.binary ? 'binary' : `+${f.added} −${f.removed}`, f.reason ? `only ${f.reason}` : ''];
  return h('li', { class: 'ck-item', 'data-item': key },
    h('div', { class: 'ck-head' }, h('code', {}, f.path), raiser(key, { what: f.path, where: '' }, '')),
    h('div', { class: 'ck-facts' }, facts.filter(Boolean).join(' · ')),
    opener(key, 'the change', true),
    state.checks.open.has(key) ? fileCode(f) : null);
}

// rowItem is something in one line that opens on its lines.
function rowItem(key, name, says, bad, code, about, ask) {
  const open = state.checks.open.has(key), raised = state.checks.raised.has(key);
  return h('li', { class: 'ck-row', 'data-item': key },
    h('button', { type: 'button', 'aria-expanded': String(open), 'data-focus': `open:${key}`, onclick: () => toggleIn(state.checks.open, key) },
      h('code', {}, name), says ? h('span', {}, says) : null, bad ? h('span', { class: 'bad' }, bad) : null),
    open ? code() : null,
    open || raised ? h('div', { class: 'ck-head' }, h('span', {}), raiser(key, about, ask)) : null);
}

function changeRowItem(i) {
  const c = state.rv.changes[i], more = state.rv.checklist.changes[i], test = isTestFile(c);
  const name = bare(c.name), says = more.doc ? firstSentence(more.doc) : test ? '' : c.summary;
  const ev = more.evidence;
  return rowItem(changeKey(i), test ? name : c.name,
    [c.kind === 'added' ? '' : CHANGE_SAYS[c.kind], says].filter(Boolean).join(' · '),
    !test && c.kind !== 'deleted' && ev && !ev.calling ? 'No test calls it directly' : '',
    () => changeCode(more.diff), aboutChange(c), test ? '' : questionFor(i));
}

// --- The summary -----------------------------------------------------------------

// checksSummary ends the review: the questions raised, and what an approval
// would rest on, what was not looked at and huginn does not know included.
function checksSummary(parts) {
  const qs = [...state.checks.raised.values()];
  const copy = (ev) => {
    const b = ev.currentTarget, text = qs.map((q) => `- ${q.what}${q.where ? ` (${q.where})` : ''}: ${q.text}`).join('\n');
    Promise.resolve().then(() => navigator.clipboard.writeText(text)).then(() => { b.textContent = 'Copied'; }, () => { b.textContent = 'The browser did not allow copying'; });
  };
  return h('section', { class: 'ck-panel', 'aria-label': 'Summary' },
    h('p', { class: 'muted' }, `${state.checks.ok.size} of ${parts.length} parts checked`),
    h('h2', { tabindex: -1 }, qs.length ? `${plural(qs.length, 'question')} to settle before you approve` : 'You have no questions left to settle'),
    qs.length ? h('ul', { class: 'ck-list ck-questions' }, qs.map((q) => h('li', {}, h('code', {}, q.what), h('span', {}, q.text || '(no question written yet)')))) : null,
    qs.length ? h('div', {}, h('button', { type: 'button', class: 'btn go', 'data-focus': 'copy', onclick: copy }, 'Copy for the merge request')) : null,
    h('h3', {}, 'What your approval rests on'),
    h('ul', { class: 'ck-list ck-ledger' }, ledger(parts)));
}

// someOf names the first few of the things left, "a, b and 3 more".
function someOf(xs, name) {
  const few = xs.slice(0, 5);
  return [few.flatMap((x, i) => [i ? ', ' : '', h('code', {}, name(x))]), xs.length > few.length ? ` and ${xs.length - few.length} more` : '', '.'];
}

function ledger(parts) {
  const rv = state.rv, cl = rv.checklist, seen = state.checks.seen;
  const line = (ok, said, ...more) => h('li', { class: ok ? 'ok' : '' }, h('b', {}, said), more.length ? h('span', {}, more.flat(Infinity)) : null);
  const name = (i) => rv.changes[i].name, unseen = (i) => !seen.has(changeKey(i));
  const pkgs = parts.filter((p) => !p.files);
  const code = pkgs.flatMap((p) => [...p.first, ...p.rest]), first = pkgs.flatMap((p) => p.first).filter(unseen), tests = pkgs.flatMap((p) => p.tests);
  const out = [];

  const funcs = code.filter((i) => cl.changes[i].evidence && rv.changes[i].kind !== 'deleted');
  const untested = funcs.filter((i) => !cl.changes[i].evidence.calling);
  if (funcs.length) {
    out.push(line(!untested.length, untested.length ? `No test calls ${untested.length} of ${plural(funcs.length, 'changed function')} directly` : 'A test calls every changed function directly',
      untested.length ? [someOf(untested, name), ' '] : '', 'huginn does not know which of their lines the tests run.'));
  }
  if (tests.length) {
    const n = tests.filter((i) => !unseen(i)).length;
    out.push(line(n === tests.length, `You opened ${n} of ${plural(tests.length, 'change')} to tests`));
  }
  if (code.length) {
    const n = code.filter((i) => !unseen(i)).length;
    out.push(line(n === code.length, `You opened the code of ${n} of ${plural(code.length, 'changed declaration')}`,
      ...(first.length ? ['Still closed, of those to read first: ', someOf(first, name)] : [])));
  }
  const lines = [...pkgs.flatMap((p) => p.outside), ...cl.files], opened = lines.filter((f) => seen.has(fileKey(f)));
  if (lines.length) {
    out.push(line(opened.length === lines.length, `You opened ${opened.length} of ${plural(lines.length, 'file')} with other changes`,
      cl.files.length ? 'huginn cannot say what files that are not Go affect.' : 'Imports, comments and other lines outside declarations.'));
  }
  const external = [...new Set(rv.focus.filter((f) => f.kind === 'external' && f.change >= 0).map((f) => f.change))];
  if (code.length) {
    out.push(rv.traced ? line(!external.some(unseen), external.length ? `${plural(external.length, 'change')} can reach the network, files or other programs` : 'Nothing it changes reaches the network, files or other programs')
      : line(false, state.tracing ? 'Still tracing what it reaches outside the process' : 'huginn did not trace what it reaches outside the process'));
  }
  if (rv.scope.length) out.push(line(false, `This covers only ${rv.scope.join(', ')}`, 'The merge request may change more than that.'));
  out.push(line(false, 'huginn does not know if CI passed', 'Nor whether this is what was asked for. Look at both in the merge request.'));
  return out;
}
