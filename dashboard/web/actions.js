// Operator actions and the inbox cards that carry them. Every action goes to the run's
// control API through the dashboard server; the kernel's refusal comes back as a toast.
import { api } from './api.js';
import { h, short, when } from './dom.js';
import { t, getLang } from './i18n.js';

let toastTimer;
export function toast(msg, bad) {
  const el = document.getElementById('toast');
  el.textContent = msg;
  el.className = bad ? 'bad' : '';
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.hidden = true; }, bad ? 6000 : 2500);
}

// refreshHooks are called after every successful action so views update at once.
const refreshHooks = new Set();
export function onActed(fn) { refreshHooks.add(fn); return () => refreshHooks.delete(fn); }

// act sends one control request. The buttons of the form it came from are disabled
// while it is in flight. It resolves to the response, or null when refused.
export async function act(runKey, req, button, okMsg) {
  const form = button && button.closest('form, .actions');
  const buttons = form ? [...form.querySelectorAll('button')] : button ? [button] : [];
  buttons.forEach((b) => { b.disabled = true; });
  try {
    const resp = await api.control(runKey, req);
    toast(okMsg ? okMsg(resp) : t('done.action'));
    refreshHooks.forEach((fn) => fn());
    return resp;
  } catch (err) {
    toast(t('error.action', { msg: err.message }), true);
    return null;
  } finally {
    buttons.forEach((b) => { b.disabled = false; });
  }
}

// textForm is a textarea + submit button; submit sends build(text) and clears on success.
export function textForm({ placeholder, label, testid, live, required = true, build, runKey, okMsg, rows = 2 }) {
  const ta = h('textarea', { rows, placeholder, 'data-testid': testid + '-text', disabled: !live, 'aria-label': placeholder });
  const btn = h('button', { type: 'submit', 'data-testid': testid + '-send', disabled: !live, title: live ? null : t('notlive') }, label);
  return h('form', {
    class: 'textform',
    onsubmit: async (ev) => {
      ev.preventDefault();
      const text = ta.value.trim();
      if (required && !text) { ta.focus(); return; }
      if (await act(runKey, build(text), btn, okMsg)) ta.value = '';
    },
  }, ta, btn);
}

function planTask(p) {
  const meta = [t('plan.owns', { paths: (p.outputs || []).join(', ') })];
  if (p.deps && p.deps.length) meta.push(t('plan.after', { deps: p.deps.join(', ') }));
  if (p.review_by && p.review_by.length) meta.push(t('plan.panel', { roles: p.review_by.join(', ') }));
  return h('li', { 'data-testid': 'plan-task' },
    h('div', null, h('b', null, p.id), ' ', h('span', { class: 'role' }, p.role), ' — ', p.title),
    h('div', { class: 'muted small' }, meta.join(' · ')),
    p.brief ? h('details', null, h('summary', null, t('task.brief')), h('p', { class: 'pre' }, p.brief)) : null);
}

// inboxCard renders one decision the human owes a run. withRun adds the run's name and goal.
export function inboxCard(item, withRun) {
  const live = item.live;
  const dis = !live;
  const title = item.kind === 'plan' ? t('inbox.plan', { n: (item.plan || []).length })
    : item.kind === 'action' ? t('inbox.action', { agent: item.agent || item.task, kind: item.intent_kind })
      : t('inbox.budget');
  const head = h('div', { class: 'card-head' },
    h('span', { class: 'pill ask' }, item.kind),
    h('b', null, title),
    item.since ? h('span', { class: 'muted small' }, t('inbox.since', { time: when(item.since, getLang()) })) : null);
  const runLine = withRun ? h('div', { class: 'small' },
    h('a', { href: `#/runs/${item.run_key}`, 'data-testid': 'inbox-run-link' }, t('inbox.run', { name: item.run_name })),
    ' — ', h('span', { class: 'muted' }, short(item.goal, 160))) : null;
  const notLive = dis ? h('div', { class: 'muted small' }, t('notlive')) : null;
  let body;
  if (item.kind === 'plan') {
    const reason = h('textarea', { rows: 2, placeholder: t('plan.reason'), 'data-testid': 'plan-reason', disabled: dis, 'aria-label': t('plan.reason') });
    body = [
      item.branch ? h('div', { class: 'small', 'data-testid': 'plan-branch' }, t('plan.branch', { branch: item.branch })) : null,
      h('ol', { class: 'plan' }, (item.plan || []).map(planTask)),
      h('form', {
        class: 'actions',
        onsubmit: (ev) => ev.preventDefault(),
      },
      h('button', { type: 'button', class: 'primary', 'data-testid': 'plan-approve', disabled: dis,
        onclick: (ev) => act(item.run_key, { op: 'approve_plan' }, ev.currentTarget) }, t('plan.approve')),
      reason,
      h('button', { type: 'button', 'data-testid': 'plan-reject', disabled: dis,
        onclick: (ev) => {
          const text = reason.value.trim();
          if (!text) { reason.focus(); reason.classList.add('want'); return; }
          act(item.run_key, { op: 'reject_plan', text }, ev.currentTarget);
        } }, t('plan.reject'))),
    ];
  } else if (item.kind === 'action') {
    body = [
      h('p', { class: 'pre quote' }, item.body),
      h('div', { class: 'small muted' }, item.task, ' — ', item.title),
      h('div', { class: 'actions' },
        h('button', { type: 'button', class: 'primary', 'data-testid': 'verdict-approve', disabled: dis,
          onclick: (ev) => act(item.run_key, { op: 'verdict', task: item.task, approve: true }, ev.currentTarget) }, t('verdict.approve')),
        h('button', { type: 'button', class: 'danger', 'data-testid': 'verdict-reject', disabled: dis,
          onclick: (ev) => act(item.run_key, { op: 'verdict', task: item.task, approve: false }, ev.currentTarget) }, t('verdict.reject'))),
    ];
  } else {
    body = [h('p', null, item.gate_kind ? t('gate.budget.' + item.gate_kind) : t('gate.budget'), ' ', h('span', { class: 'muted' }, item.reason)), budgetForm(item.run_key, live, item.gate_kind)];
  }
  return h('article', { class: 'card inbox-item', 'data-testid': 'inbox-item', 'data-kind': item.kind }, head, runLine, notLive, body);
}

// budgetForm extends the limits and offers the wrap-up.
export function budgetForm(runKey, live, gateKind) {
  const usd = h('input', { type: 'number', min: 0, step: '0.5', placeholder: t('budget.usd'), 'aria-label': t('budget.usd'), 'data-testid': 'budget-usd', disabled: !live, value: gateKind === 'wall' ? null : '1' });
  const wall = h('input', { type: 'text', placeholder: t('budget.wall'), 'aria-label': t('budget.wall'), 'data-testid': 'budget-wall', disabled: !live, size: 8, value: gateKind === 'wall' ? '30m' : null });
  const tasks = h('input', { type: 'number', min: 0, step: 1, placeholder: t('budget.tasks'), 'aria-label': t('budget.tasks'), 'data-testid': 'budget-tasks', disabled: !live });
  return h('form', {
    class: 'actions budget',
    onsubmit: (ev) => {
      ev.preventDefault();
      act(runKey, { op: 'extend_budget', add_usd: Number(usd.value || 0), add_tasks: Number(tasks.value || 0), add_wall: wall.value.trim() }, ev.submitter);
    },
  }, usd, wall, tasks,
  h('button', { type: 'submit', class: 'primary', 'data-testid': 'budget-extend', disabled: !live }, t('budget.extend')),
  h('button', { type: 'button', 'data-testid': 'budget-wrapup', disabled: !live,
    onclick: (ev) => { if (confirm(t('budget.wrapup.confirm'))) act(runKey, { op: 'wrap_up' }, ev.currentTarget); } }, t('budget.wrapup')));
}
