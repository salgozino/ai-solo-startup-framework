// Router and shell. Routes: #/ (runs), #/inbox, #/runs/<key>[/<task>].
import { api } from './api.js';
import { h, clear } from './dom.js';
import { initI18n, setLang, getLang, t } from './i18n.js';
import { onActed } from './actions.js';
import { renderRuns, renderInbox, inboxSig } from './lists.js';
import { mountRun } from './run.js';

const app = document.getElementById('app');
let current = null; // { name, key?, destroy?, select? }
let overview = null;
let lastSig = {};

function route() {
  const parts = location.hash.replace(/^#\/?/, '').split('/').filter(Boolean);
  if (parts[0] === 'runs' && parts[1]) return { name: 'run', key: parts[1], task: parts[2] || null };
  if (parts[0] === 'inbox') return { name: 'inbox' };
  return { name: 'runs' };
}

function translateShell() {
  document.title = t('brand');
  document.querySelectorAll('[data-i18n]').forEach((el) => { el.textContent = t(el.dataset.i18n); });
  document.querySelectorAll('[data-lang]').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.lang === getLang())));
}

function navActive(name) {
  document.querySelector('[data-testid=nav-runs]').classList.toggle('active', name === 'runs');
  document.querySelector('[data-testid=nav-inbox]').classList.toggle('active', name === 'inbox');
}

function drawBadge() {
  const n = overview ? (overview.inbox || []).length : 0;
  const b = document.querySelector('[data-testid=inbox-badge]');
  b.hidden = n === 0;
  b.textContent = String(n);
}

function drawList(force) {
  if (!overview || !current) return;
  if (current.name === 'runs') {
    const sig = JSON.stringify(overview.runs);
    if (force || sig !== lastSig.runs) { lastSig.runs = sig; renderRuns(app, overview); }
  } else if (current.name === 'inbox') {
    const sig = inboxSig(overview.inbox);
    if (force || sig !== lastSig.inbox) { lastSig.inbox = sig; renderInbox(app, overview); }
  }
}

async function poll(force) {
  try {
    overview = await api.overview();
  } catch (err) {
    if (current && current.name !== 'run') clear(app, h('p', { class: 'bad' }, t('error.load', { msg: err.message })));
    return;
  }
  drawBadge();
  drawList(force);
}

function show(force) {
  const r = route();
  navActive(r.name);
  if (current && current.name === 'run' && r.name === 'run' && current.key === r.key && !force) {
    current.select(r.task);
    return;
  }
  if (current && current.destroy) current.destroy();
  if (r.name === 'run') {
    current = { name: 'run', ...mountRun(app, r.key, r.task) };
    return;
  }
  current = { name: r.name };
  lastSig = {};
  if (overview) drawList(true);
  else clear(app, h('p', { class: 'muted' }, t('loading')));
  poll(true);
}

async function main() {
  await initI18n();
  translateShell();
  document.querySelectorAll('[data-lang]').forEach((b) => b.addEventListener('click', () => {
    setLang(b.dataset.lang);
    translateShell();
    show(true);
  }));
  window.addEventListener('hashchange', () => show(false));
  onActed(() => poll(true));
  show(true);
  if (current && current.name === 'run') poll(false); // the badge, on a run page too
  setInterval(() => poll(false), 2000);
}

main();
