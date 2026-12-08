// How one swarm event reads in the timeline, and which filter it belongs to.
import { t, has } from './i18n.js';
import { money, duration, short } from './dom.js';

const categories = {
  decisions: ['plan.proposed', 'plan.rejected', 'swarm.paused', 'swarm.resumed', 'approval.required', 'approval.granted',
    'approval.denied', 'budget.extended', 'budget.denied', 'swarm.started', 'swarm.finished', 'review.verdict', 'notify.sent', 'notify.failed',
    'branch.proposed', 'workspace.delivered', 'workspace.delivery_failed'],
  tasks: ['task.created', 'task.waiting', 'task.in_review', 'task.rework', 'task.nudged', 'task.completed', 'task.failed',
    'task.canceled', 'review.verdict', 'agent.spawned', 'plan.overlap_rejected', 'workspace.error', 'workspace.unowned'],
  messages: ['message.sent', 'note.injected'],
  turns: ['turn.started', 'turn.ended', 'turn.interrupted', 'swarm.recovered', 'action.executed', 'action.denied', 'action.failed', 'tool.denied'],
  costs: ['turn.usage', 'turn.ended', 'budget.extended', 'swarm.finished'],
};

// matches reports whether event e passes the filter.
export function matches(e, filter) {
  if (filter === 'all') return e.type !== 'turn.usage';
  if (filter === 'costs') return e.type === 'turn.usage' || ((e.type === 'turn.ended' || e.type === 'swarm.finished') && (e.data.usage || e.data.swarm_usd));
  return (categories[filter] || []).includes(e.type);
}

// level classifies an event for its colour.
export function level(e) {
  const d = e.data || {};
  if (['task.failed', 'action.failed', 'workspace.error', 'notify.failed', 'budget.denied', 'workspace.delivery_failed'].includes(e.type) || (e.type === 'turn.ended' && d.error)) return 'bad';
  if (['plan.proposed', 'swarm.paused', 'approval.required'].includes(e.type)) return 'ask';
  if (['task.completed', 'swarm.finished', 'approval.granted', 'action.executed', 'workspace.delivered'].includes(e.type)) return 'good';
  return '';
}

export function describe(e) {
  const d = e.data || {};
  const who = [e.task, e.agent].filter(Boolean).join(' ');
  let key = 'ev.' + e.type;
  if (e.type === 'swarm.resumed' && d.verdict) key += '.' + d.verdict;
  if (e.type === 'turn.started' && d.resumed) key += '.resumed';
  if (e.type === 'turn.ended' && d.error) key += '.error';
  if (!has(key)) return `${e.type} ${who}`.trim();
  const usage = d.usage || d.turn_usage;
  return t(key, {
    who,
    task: e.task,
    agent: e.agent,
    goal: short(d.goal, 240),
    status: d.status ? t('outcome.' + d.status) : '',
    usd: e.type === 'swarm.finished' ? money(d.swarm_usd) : e.type === 'budget.extended' ? money(d.add_usd) : money(usage && usage.cost_usd),
    wall: e.type === 'swarm.finished' ? duration(d.wall_s) : d.add_wall || '',
    tasks: d.add_tasks || 0,
    gate: d.gate,
    reason: short(d.reason, 240),
    n: (d.tasks || []).length,
    paths: short((d.outputs || []).join(', '), 200),
    role: d.role,
    title: short(d.title, 120),
    turn: d.turn,
    error: short(d.error, 240),
    on: (d.on || []).join(', '),
    roles: (d.review_by || []).join(', '),
    summary: short(d.summary, 240),
    of: d.review_of,
    verdict: d.verdict,
    from: d.from,
    to: d.to,
    body: short(d.body || (d.intent && d.intent.payload && d.intent.payload.body), 240),
    kind: d.kind || (d.intent && d.intent.kind) || '',
    tool: d.tool,
    branch: d.branch,
  });
}
