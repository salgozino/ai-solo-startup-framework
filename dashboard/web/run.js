// The run page: header and budget, gate banner, the run's inbox, the task tree with the
// selected task's detail, and the timeline. Live runs stream their events (SSE); each batch
// re-fetches the snapshot, debounced. Sections redraw only when their data changed, so a
// note being typed is never wiped by an update.
import { api } from './api.js';
import { h, clear, money, duration, clock, short } from './dom.js';
import { t } from './i18n.js';
import { act, onActed, textForm, inboxCard, budgetForm } from './actions.js';
import { statePill, inboxSig } from './lists.js';
import { describe, matches, level } from './events.js';
import { transcriptView } from './transcript.js';

const TERMINAL = ['done', 'failed', 'canceled'];

// repoLine shows where a seeded run started, its delivery branch and the delivery.
function repoLine(s) {
  if (!s.seed) return null;
  const sha = (s.seed.commit || '').slice(0, 12);
  return h('div', { class: 'repo', 'data-testid': 'run-repo' },
    h('span', null, t('run.seed'), ': ', h('code', { 'data-testid': 'run-seed' }, `${s.seed.repo} @ ${s.seed.ref} (${sha})`)),
    s.seed.dirty ? h('span', { class: 'muted small' }, ' — ', t('run.dirty')) : null,
    h('span', null, ' · ', t('run.branch'), ': ',
      s.branch ? [h('code', { 'data-testid': 'run-branch' }, s.branch), ' ', h('span', { class: 'muted small' }, t(s.branch_fixed ? 'run.branch.fixed' : 'run.branch.proposed'))]
        : h('span', { class: 'muted' }, t('run.branch.none'))),
    s.delivered ? h('span', { class: 'good' }, ' · ', t('run.delivered'), ' ', h('code', { 'data-testid': 'run-delivered' }, s.delivered), ' ', h('span', { class: 'muted small' }, t('run.delivered.note'))) : null,
    s.delivery_error ? h('div', { class: 'bad small' }, t('run.delivery_failed', { error: s.delivery_error })) : null);
}

export function mountRun(root, key, selected) {
  const st = { key, selected, view: null, events: [], seq: 0, filter: 'all', onlySelected: false, sigs: {}, es: null, timer: null, dead: false };
  const el = {
    head: h('div', { class: 'run-head' }),
    banner: h('div', { class: 'banners' }),
    stats: h('div', { class: 'stats', 'data-testid': 'run-stats' }),
    ctl: h('div', { class: 'runctl' }),
    inbox: h('div', { class: 'cards', 'data-testid': 'run-inbox' }),
    tree: h('nav', { class: 'tree', 'data-testid': 'task-tree', 'aria-label': t('run.tree') }),
    info: h('div', { class: 'info' }),
    dctl: h('div', { class: 'dctl' }),
    turns: h('div', { class: 'turns' }),
    tl: h('ol', { class: 'timeline', 'data-testid': 'timeline' }),
  };
  const filterSel = h('select', { 'data-testid': 'tl-filter', 'aria-label': t('tl.filter'), onchange: (e) => { st.filter = e.target.value; drawTimeline(); } },
    ['all', 'decisions', 'tasks', 'messages', 'turns', 'costs'].map((f) => h('option', { value: f }, t('tl.' + f))));
  const onlySel = h('input', { type: 'checkbox', 'data-testid': 'tl-only-selected', onchange: (e) => { st.onlySelected = e.target.checked; drawTimeline(); } });

  clear(root, h('section', { class: 'run', 'data-testid': 'run-view' },
    h('a', { href: '#/', class: 'back' }, t('back')),
    el.head, el.banner, el.stats, el.ctl, el.inbox,
    h('div', { class: 'grid' },
      h('div', { class: 'panel' }, h('h2', null, t('run.tree')), el.tree),
      h('div', { class: 'panel detail', 'data-testid': 'task-detail' }, el.info, el.dctl, el.turns)),
    h('div', { class: 'panel' },
      h('div', { class: 'tl-head' }, h('h2', null, t('run.timeline')),
        h('label', null, t('tl.filter'), ' ', filterSel),
        h('label', null, onlySel, ' ', t('tl.selected'))),
      el.tl)));

  function changed(name, value) {
    const sig = JSON.stringify(value);
    if (st.sigs[name] === sig) return false;
    st.sigs[name] = sig;
    return true;
  }

  async function refresh() {
    if (st.dead) return;
    try {
      st.view = await api.run(key);
    } catch (err) {
      clear(el.head, h('p', { class: 'bad' }, t('error.load', { msg: err.message })));
      return;
    }
    draw();
  }

  function schedule() {
    clearTimeout(st.timer);
    st.timer = setTimeout(refresh, 250);
  }

  function draw() {
    const v = st.view;
    if (!v) return;
    const s = v.summary;
    const snap = v.snapshot;
    if (changed('head', [s.name, s.state, s.outcome, s.dir, s.swarm, s.seed, s.branch, s.branch_fixed, s.delivered, s.delivery_error])) {
      clear(el.head, h('h1', null, s.name, ' ', statePill(s)), h('div', { class: 'muted small mono' }, s.swarm, ' · ', s.dir), repoLine(s));
    }
    if (changed('banner', [s.state, s.gate, s.gate_reason, s.gate_kind, s.live, s.resume_cmd, s.error])) drawBanner(s);
    drawStats(s, snap);
    if (changed('ctl', [s.live, s.gate, s.state])) drawControls(s);
    if (changed('inbox', inboxSig(v.inbox))) clear(el.inbox, (v.inbox || []).map((i) => inboxCard(i, false)));
    drawTree(snap);
    drawDetail(snap, s);
  }

  function drawBanner(s) {
    const items = [];
    if (s.error) items.push(h('div', { class: 'banner bad' }, s.error));
    if (s.state === 'interrupted') {
      const cmd = h('code', { 'data-testid': 'resume-cmd' }, s.resume_cmd);
      items.push(h('div', { class: 'banner muted', 'data-testid': 'interrupted-banner' }, h('p', null, t('interrupted.banner')),
        h('div', { class: 'copyline' }, cmd, h('button', { type: 'button', onclick: (e) => {
          navigator.clipboard && navigator.clipboard.writeText(s.resume_cmd);
          e.currentTarget.textContent = t('copied');
        } }, t('copy')))));
    } else if (s.gate === 'plan') {
      items.push(h('div', { class: 'banner ask', 'data-testid': 'gate-banner' }, t('gate.plan')));
    } else if (s.gate === 'budget') {
      items.push(h('div', { class: 'banner ask', 'data-testid': 'gate-banner' }, s.gate_kind ? t('gate.budget.' + s.gate_kind) : t('gate.budget')));
    } else if (s.gate === 'operator') {
      items.push(h('div', { class: 'banner ask', 'data-testid': 'gate-banner' }, t('gate.operator', { reason: s.gate_reason })));
    }
    clear(el.banner, items);
  }

  function bar(value, limit) {
    const pct = limit > 0 ? Math.min(100, (value / limit) * 100) : 0;
    return h('div', { class: 'bar' + (pct >= 90 ? ' hot' : '') }, h('span', { style: `width:${pct.toFixed(1)}%` }));
  }

  function drawStats(s, snap) {
    const root = (snap.Tasks || [])[0];
    clear(el.stats,
      h('div', { class: 'stat goal' }, h('div', { class: 'label' }, t('run.goal')), h('p', { class: 'pre clamp', 'data-testid': 'run-goal' }, s.goal)),
      h('div', { class: 'stat' }, h('div', { class: 'label' }, t('run.cost')),
        h('div', { class: 'value', 'data-testid': 'run-cost' }, money(s.usd), ' ', h('span', { class: 'muted small' }, s.max_usd ? t('run.of', { limit: money(s.max_usd) }) : t('run.nolimit'))),
        s.max_usd ? bar(s.usd, s.max_usd) : null),
      h('div', { class: 'stat' }, h('div', { class: 'label' }, t('run.active')),
        h('div', { class: 'value' }, duration(s.active_s), ' ', h('span', { class: 'muted small' }, s.wall_s ? t('run.of', { limit: duration(s.wall_s) }) : t('run.nolimit'))),
        s.wall_s ? bar(s.active_s, s.wall_s) : null),
      h('div', { class: 'stat' }, h('div', { class: 'label' }, t('run.tasks')),
        h('div', { class: 'value', 'data-testid': 'run-tasks' }, `${s.tasks_done}/${s.tasks}`, s.tasks_failed ? h('span', { class: 'bad small' }, ` · ${s.tasks_failed} ✗`) : null)),
      h('div', { class: 'stat' }, h('div', { class: 'label' }, t('run.agents')), h('div', { class: 'value' }, String(s.running))),
      s.state === 'finished' && root && root.Summary ? h('div', { class: 'stat goal' }, h('div', { class: 'label' }, t('run.result')), h('p', { class: 'pre', 'data-testid': 'run-result' }, root.Summary)) : null);
  }

  function drawControls(s) {
    if (s.state === 'finished') { clear(el.ctl); return; }
    const live = s.live;
    const pause = s.gate === 'operator'
      ? h('button', { type: 'button', class: 'primary', 'data-testid': 'run-unpause', disabled: !live, onclick: (e) => act(key, { op: 'resume' }, e.currentTarget) }, t('run.unpause'))
      : h('button', { type: 'button', 'data-testid': 'run-pause', disabled: !live, onclick: (e) => act(key, { op: 'pause', text: t('run.pause.reason') }, e.currentTarget) }, t('run.pause'));
    clear(el.ctl,
      h('div', { class: 'actions' }, pause),
      h('details', { class: 'ctlbox' }, h('summary', { 'data-testid': 'run-message-open' }, t('run.message')),
        textForm({ placeholder: t('run.message.ph'), label: t('run.send'), testid: 'run-message', live, runKey: key, build: (text) => ({ op: 'note', task: 't0', text }) })),
      h('details', { class: 'ctlbox' }, h('summary', { 'data-testid': 'run-broadcast-open' }, t('run.broadcast')),
        textForm({ placeholder: t('run.broadcast.ph'), label: t('run.broadcast'), testid: 'run-broadcast', live, runKey: key, build: (text) => ({ op: 'broadcast', text }),
          okMsg: (r) => t('run.broadcast.sent', { n: r.reached || 0 }) })),
      s.gate !== 'budget' ? h('details', { class: 'ctlbox' }, h('summary', { 'data-testid': 'run-budget-open' }, t('budget.extend')), budgetForm(key, live, '')) : null);
  }

  function drawTree(snap) {
    const tasks = snap.Tasks || [];
    if (!changed('tree', [tasks.map((x) => [x.ID, x.Status, x.Agent, x.Turns, x.USD.toFixed(4), x.Verdict, x.PendingKind]), st.selected])) return;
    const kids = {};
    tasks.forEach((x) => { (kids[x.Parent] = kids[x.Parent] || []).push(x); });
    const node = (x) => h('li', null,
      h('button', { type: 'button', class: 'node' + (x.ID === st.selected ? ' sel' : ''), 'data-testid': 'task-node', 'data-task': x.ID, 'data-status': x.Status,
        onclick: () => select(x.ID) },
      h('span', { class: 'dot ' + x.Status, title: t('status.' + x.Status) }),
      h('span', { class: 'id' }, x.ID),
      h('span', { class: 'who' }, x.Agent || x.Role),
      x.Kind === 'review' ? h('span', { class: 'tag' }, t('task.review')) : null,
      h('span', { class: 'title' }, short(x.Title, 70)),
      x.PendingKind ? h('span', { class: 'pill ask small' }, x.PendingKind) : null,
      x.Turns ? h('span', { class: 'muted small' }, `${x.Turns}× · ${money(x.USD)}`) : null),
      kids[x.ID] ? h('ul', null, kids[x.ID].map(node)) : null);
    clear(el.tree, h('ul', null, (kids[''] || []).map(node)));
  }

  function field(label, value, testid) {
    if (value == null || value === '' || (Array.isArray(value) && !value.length)) return null;
    return h('div', { class: 'field' }, h('div', { class: 'label' }, label),
      h('div', { class: 'pre', 'data-testid': testid }, Array.isArray(value) ? value.join(', ') : String(value)));
  }

  function drawDetail(snap, s) {
    const task = (snap.Tasks || []).find((x) => x.ID === st.selected);
    if (!task) {
      if (changed('info', null)) { clear(el.info, h('p', { class: 'muted' }, t('task.select'))); clear(el.dctl); clear(el.turns); }
      return;
    }
    if (changed('info', task)) {
      clear(el.info,
        h('h2', null, h('span', { class: 'dot ' + task.Status }), ' ', task.ID, ' — ', task.Title),
        h('div', { class: 'chips' },
          h('span', { class: 'pill', 'data-testid': 'task-status' }, t('status.' + task.Status)),
          h('span', null, t('task.role'), ': ', h('b', null, task.Role)),
          task.Agent ? h('span', null, t('task.agent'), ': ', h('b', null, task.Agent)) : null,
          h('span', null, t('task.turns'), ': ', h('b', null, String(task.Turns))),
          h('span', null, t('task.cost'), ': ', h('b', null, money(task.USD))),
          task.Attempt ? h('span', null, t('task.attempt'), ': ', h('b', null, String(task.Attempt))) : null),
        task.PendingKind ? h('div', { class: 'banner ask' }, t('task.pending', { kind: task.PendingKind, body: task.PendingBody })) : null,
        field(t('task.summary'), task.Summary, 'task-summary'),
        field(t('task.verdict'), task.Verdict),
        field(t('task.brief'), task.Brief, 'task-brief'),
        field(t('task.waiting'), task.WaitOn),
        field(t('task.deps'), task.Deps),
        field(t('task.outputs'), task.Outputs, 'task-outputs'),
        field(t('task.artifacts'), task.Artifacts),
        field(t('task.reviewers'), task.ReviewBy),
        field(t('task.feedback'), task.Feedback),
        field(t('task.unowned'), task.Unowned));
    }
    const live = s.live;
    const open = !TERMINAL.includes(task.Status) && s.state !== 'finished';
    if (changed('dctl', [task.ID, open, live])) {
      clear(el.dctl, open ? [
        h('h3', null, t('task.note')),
        textForm({ placeholder: t('task.note.ph'), label: t('run.send'), testid: 'task-note', live, runKey: key, build: (text) => ({ op: 'note', task: task.ID, text }) }),
        h('div', { class: 'actions' }, h('button', { type: 'button', class: 'danger', 'data-testid': 'task-kill', disabled: !live,
          onclick: (e) => { if (confirm(t('task.kill.confirm', { id: task.ID }))) act(key, { op: 'kill', task: task.ID }, e.currentTarget); } }, t('task.kill'))),
      ] : []);
    }
    if (changed('turns', [task.ID, task.Turns, task.Status])) clear(el.turns, transcriptView(key, task));
  }

  // select shows a task. Clicking the selected task again keeps it: a toggle hid the
  // detail of a task the user had just asked to see (found by the real-run validation).
  function select(id) {
    st.selected = id;
    const base = `#/runs/${key}`;
    history.replaceState(null, '', st.selected ? `${base}/${st.selected}` : base);
    draw();
    if (st.onlySelected) drawTimeline();
  }

  function drawTimeline() {
    let evs = st.events.filter((e) => matches(e, st.filter));
    if (st.onlySelected && st.selected) evs = evs.filter((e) => e.task === st.selected || (e.data && (e.data.to === st.selected || e.data.from === st.selected)));
    const shown = evs.slice(-500).reverse();
    clear(el.tl, shown.length ? shown.map((e) => h('li', { class: level(e), 'data-testid': 'tl-event', 'data-type': e.type },
      h('time', null, clock(e.ts)),
      e.task ? h('button', { type: 'button', class: 'link mono', onclick: () => select(e.task) }, e.task) : h('span', null),
      h('span', { class: 'text' }, describe(e)))) : h('li', { class: 'muted' }, t('tl.empty')));
  }

  function addEvents(evs) {
    let added = false;
    for (const e of evs) {
      if (e.seq <= st.seq) continue;
      st.events.push(e);
      st.seq = e.seq;
      added = true;
    }
    if (added) drawTimeline();
    return added;
  }

  async function start() {
    clear(el.head, h('p', { class: 'muted' }, t('loading')));
    await refresh();
    try {
      addEvents((await api.events(key, 0)).events || []);
    } catch { /* drawn by refresh */ }
    drawTimeline();
    if (st.dead) return;
    st.es = api.stream(key, st.seq);
    st.es.addEventListener('swarm', (m) => {
      if (addEvents([JSON.parse(m.data)])) schedule();
    });
  }

  const offActed = onActed(schedule);
  const poll = setInterval(refresh, 5000); // liveness can change without an event (a crash)
  start();

  return {
    key,
    select(id) { if (id !== st.selected) { st.selected = id || null; draw(); } },
    destroy() {
      st.dead = true;
      clearInterval(poll);
      clearTimeout(st.timer);
      offActed();
      if (st.es) st.es.close();
    },
  };
}
