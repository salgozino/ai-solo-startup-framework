// The runs list and the global inbox. Both are drawn from /api/overview, polled.
import { h, clear, money, duration, when, short } from './dom.js';
import { t, getLang } from './i18n.js';
import { inboxCard } from './actions.js';

export function statePill(s) {
  const label = s.state === 'finished' && s.outcome ? `${t('state.finished')} · ${t('outcome.' + s.outcome)}` : t('state.' + s.state);
  const cls = s.state === 'finished' ? (s.outcome === 'done' ? 'good' : 'bad') : s.state === 'paused' ? 'ask' : s.state === 'interrupted' ? 'muted' : 'run';
  return h('span', { class: 'pill ' + cls, 'data-testid': 'run-state', 'data-state': s.state }, label);
}

export function renderRuns(root, ov) {
  const runs = ov.runs || [];
  if (!runs.length) {
    return clear(root, h('h1', null, t('runs.title')), h('p', { class: 'muted', 'data-testid': 'runs-empty' }, t('runs.empty')));
  }
  const rows = runs.map((r) => h('tr', { 'data-testid': 'run-row', 'data-key': r.key },
    h('td', null, h('a', { href: `#/runs/${r.key}`, 'data-testid': 'run-link' }, r.name),
      r.pending ? h('div', null, h('span', { class: 'pill ask small' }, t('runs.pending', { n: r.pending }))) : null),
    h('td', null, statePill(r)),
    h('td', { class: 'goal' }, short(r.goal, 140)),
    h('td', { class: 'num' }, `${r.tasks_done}/${r.tasks}`),
    h('td', { class: 'num' }, money(r.usd), r.max_usd ? h('span', { class: 'muted' }, ' / ' + money(r.max_usd)) : null),
    h('td', { class: 'num' }, duration(r.active_s)),
    h('td', { class: 'muted' }, when(r.last_at, getLang()))));
  return clear(root, h('h1', null, t('runs.title')),
    h('div', { class: 'tablewrap' }, h('table', { class: 'runs' },
      h('thead', null, h('tr', null, ['run', 'state', 'goal', 'tasks', 'cost', 'active', 'last'].map((c) => h('th', null, t('runs.col.' + c))))),
      h('tbody', null, rows))));
}

// inboxSig identifies the inbox content so a poll that changed nothing does not redraw
// (and wipe a reason being typed).
export function inboxSig(items) {
  return JSON.stringify((items || []).map((i) => [i.run_key, i.kind, i.task, i.since, i.live, (i.plan || []).length]));
}

export function renderInbox(root, ov) {
  const items = ov.inbox || [];
  return clear(root, h('h1', null, t('inbox.title')),
    items.length ? h('div', { class: 'cards' }, items.map((i) => inboxCard(i, true)))
      : h('p', { class: 'muted', 'data-testid': 'inbox-empty' }, t('inbox.empty')));
}
