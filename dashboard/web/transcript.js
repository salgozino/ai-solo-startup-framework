// A task's turns: pick one to read what the agent said and which tools it called.
import { api } from './api.js';
import { h, clear, clock } from './dom.js';
import { t } from './i18n.js';

export function transcriptView(runKey, task) {
  if (!task.Turns) return [];
  const body = h('div', { class: 'transcript', 'data-testid': 'transcript' });
  const buttons = [];
  for (let n = 1; n <= task.Turns; n++) {
    const b = h('button', { type: 'button', 'data-testid': 'turn-button', 'data-turn': n, onclick: () => load(n, b) }, t('task.transcript.turn', { n }));
    buttons.push(b);
  }
  async function load(n, b) {
    buttons.forEach((x) => x.classList.toggle('sel', x === b));
    clear(body, h('p', { class: 'muted' }, t('loading')));
    try {
      const tr = await api.transcript(runKey, task.ID, n);
      const entries = tr.entries || [];
      clear(body, entries.length ? entries.map(entry) : h('p', { class: 'muted' }, t('task.transcript.none')));
    } catch {
      clear(body, h('p', { class: 'muted' }, t('task.transcript.none')));
    }
  }
  return [h('h3', null, t('task.transcript')), h('div', { class: 'actions turns-pick' }, buttons), body];
}

function entry(e) {
  const head = h('div', { class: 'tr-head' }, h('span', { class: 'tag' }, e.kind), e.tool ? h('b', { class: 'mono' }, e.tool) : null,
    e.is_error ? h('span', { class: 'pill bad small' }, 'error') : null, h('time', { class: 'muted small' }, clock(e.ts)));
  const text = e.kind === 'tool_call' ? e.input : e.kind === 'tool_result' ? e.output : e.text;
  const pre = h('pre', { class: 'tr-body' }, text || '');
  if (e.truncated) pre.append('\n…');
  return h('div', { class: 'tr-entry ' + e.kind, 'data-testid': 'transcript-entry', 'data-kind': e.kind },
    head, e.kind === 'text' ? pre : h('details', { open: e.kind === 'tool_call' }, h('summary', null, ''), pre));
}
