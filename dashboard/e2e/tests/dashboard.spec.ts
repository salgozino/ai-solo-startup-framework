import { test, expect, Page, APIRequestContext } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

// Every spec runs twice: project "en" (en-US, light) and project "es" (es-AR, dark). The
// expected texts come from the same dictionaries the app ships, so a spec also proves the
// page is in the browser's language.
const dicts: Record<string, Record<string, string>> = {
  en: JSON.parse(readFileSync(join(__dirname, '../../web/i18n/en.json'), 'utf8')),
  es: JSON.parse(readFileSync(join(__dirname, '../../web/i18n/es.json'), 'utf8')),
};
let L = 'en';
function tr(key: string, vars: Record<string, string | number> = {}) {
  return dicts[L][key].replace(/\{(\w+)\}/g, (_, k) => String(vars[k] ?? ''));
}

const admin = 'http://127.0.0.1:18091';
type State = { keys: Record<string, string>; telegram: number };

async function reset(request: APIRequestContext): Promise<State> {
  expect((await request.post(`${admin}/reset`)).ok()).toBeTruthy();
  return (await request.get(`${admin}/state`)).json();
}

async function signIn(page: Page) {
  await page.goto('/?token=e2e-token');
  await expect(page).toHaveURL(/\/$/);
}

const node = (page: Page, id: string) => page.locator(`[data-testid=task-node][data-task=${id}]`);
const timeline = (page: Page) => page.getByTestId('timeline');

test.beforeEach(async ({}, info) => { L = info.project.name; });

test('without the token the dashboard shows nothing', async ({ page }) => {
  const resp = await page.goto('/');
  expect(resp!.status()).toBe(401);
  await expect(page.getByText('company dashboard').first()).toBeVisible();
  const api = await page.request.get('/api/overview');
  expect(api.status()).toBe(401);
});

test('runs list: every run with its state, the inbox badge, and the language switch', async ({ page, request }) => {
  await reset(request);
  await signIn(page);
  await expect(page.locator('html')).toHaveAttribute('lang', L);
  await expect(page.getByTestId('nav-runs')).toHaveText(tr('nav.runs'));
  const rows = page.getByTestId('run-row');
  await expect(rows).toHaveCount(4);
  const state = (name: string) => rows.filter({ has: page.getByRole('link', { name, exact: true }) }).getByTestId('run-state');
  await expect(state('live')).toHaveAttribute('data-state', 'paused');
  await expect(state('budget')).toHaveAttribute('data-state', 'paused');
  await expect(state('interrupted')).toHaveText(tr('state.interrupted'));
  await expect(state('finished')).toHaveText(`${tr('state.finished')} · ${tr('outcome.done')}`);
  await expect(page.getByTestId('inbox-badge')).toHaveText('2');

  // switch to the other language; the choice survives a reload
  const other = L === 'en' ? 'es' : 'en';
  await page.getByTestId(`lang-${other}`).click();
  L = other;
  await expect(page.getByTestId('nav-runs')).toHaveText(tr('nav.runs'));
  await expect(state('interrupted')).toHaveText(tr('state.interrupted'));
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('lang', other);
  await expect(page.getByRole('heading', { name: tr('runs.title') })).toBeVisible();
});

test('a finished run shows its result and offers no controls', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.finished}`);
  await expect(page.getByTestId('run-state')).toHaveText(`${tr('state.finished')} · ${tr('outcome.done')}`);
  await expect(page.getByTestId('run-result')).toHaveText('App and docs delivered.');
  await expect(page.getByTestId('run-pause')).toHaveCount(0);
  await expect(page.getByTestId('task-node')).toHaveCount(4);
  await node(page, 't3').click(); // the review task
  await expect(page.getByTestId('task-summary')).toHaveText('Reads well.');
  await expect(page.getByTestId('task-note-text')).toHaveCount(0);
  await expect(timeline(page).getByText(tr('ev.swarm.finished', { status: tr('outcome.done'), usd: '$0.05', wall: '' }).trim(), { exact: false })).toBeVisible();
});

test('an interrupted run shows the resume command and disables every action', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.interrupted}`);
  await expect(page.getByTestId('interrupted-banner')).toContainText(tr('interrupted.banner'));
  await expect(page.getByTestId('resume-cmd')).toHaveText(/^company swarm resume --run \/.*\/runs\/interrupted$/);
  await expect(page.getByTestId('run-pause')).toBeDisabled();
  await node(page, 't0').click();
  await expect(page.getByTestId('task-note-send')).toBeDisabled();
  await expect(page.getByTestId('task-kill')).toBeDisabled();
});

test('live run: reject the plan with a reason, approve the new one, steer it and see it finish', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.live}`);
  await expect(page.getByTestId('gate-banner')).toHaveText(tr('gate.plan'));
  const card = page.getByTestId('run-inbox').getByTestId('inbox-item');
  await expect(card).toHaveAttribute('data-kind', 'plan');
  await expect(card.getByTestId('plan-task')).toHaveCount(2);
  await expect(card.getByTestId('plan-task').nth(1)).toContainText(tr('plan.panel', { roles: 'reviewer-qa' }));

  // a rejection needs a reason: nothing is sent without one
  await card.getByTestId('plan-reject').click();
  await expect(card.getByTestId('plan-reason')).toBeFocused();
  await expect(timeline(page).locator('[data-type="plan.rejected"]')).toHaveCount(0);
  await card.getByTestId('plan-reason').fill('Split the docs into their own reviewed task');
  await card.getByTestId('plan-reject').click();
  // pushed over the event stream: well before the 5s snapshot poll
  await expect(timeline(page).getByText(tr('ev.plan.rejected', { reason: 'Split the docs into their own reviewed task' }))).toBeVisible({ timeout: 2000 });
  await expect(timeline(page).locator('[data-type="plan.proposed"]')).toHaveCount(2);

  // the second plan: approve it
  await expect(card.getByTestId('plan-approve')).toBeEnabled();
  await card.getByTestId('plan-approve').click();
  await expect(page.getByTestId('gate-banner')).toHaveCount(0);
  await expect(page.getByTestId('run-state')).toHaveAttribute('data-state', 'running');
  const engineer = page.locator('[data-testid=task-node][data-status=running]').filter({ hasText: 'engineer' });
  await expect(engineer).toBeVisible();

  // a note to the running engineer
  await engineer.click();
  await page.getByTestId('task-note-text').fill('Use plain text, no markdown.');
  await page.getByTestId('task-note-send').click();
  await expect(timeline(page).getByText('Use plain text, no markdown.')).toBeVisible();
  await expect(page.getByTestId('task-note-text')).toHaveValue('');

  // a message to the coordinator is a note to t0
  await page.getByTestId('run-message-open').click();
  await page.getByTestId('run-message-text').fill('Keep the README under 20 lines.');
  await page.getByTestId('run-message-send').click();
  await expect(timeline(page).getByText(tr('ev.note.injected', { from: 'operator', to: 't0', body: 'Keep the README under 20 lines.' }))).toBeVisible();

  // pause and resume
  await page.getByTestId('run-pause').click();
  await expect(page.getByTestId('gate-banner')).toHaveText(tr('gate.operator', { reason: tr('run.pause.reason') }));
  await expect(page.getByTestId('run-state')).toHaveAttribute('data-state', 'paused');
  await page.getByTestId('run-unpause').click();
  await expect(page.getByTestId('gate-banner')).toHaveCount(0);

  // let the engineer finish; the coordinator then asks to message the owner
  await request.post(`${admin}/release`);
  const action = page.getByTestId('run-inbox').locator('[data-testid=inbox-item][data-kind=action]');
  await expect(action).toBeVisible({ timeout: 15000 });
  await expect(action).toContainText('the app is ready');
  await expect(page.getByTestId('inbox-badge')).toHaveText('2'); // this action + the budget run
  await action.getByTestId('verdict-approve').click();
  await expect(page.getByTestId('run-state')).toHaveText(`${tr('state.finished')} · ${tr('outcome.done')}`, { timeout: 15000 });
  await expect(page.getByTestId('run-result')).toHaveText('App and docs delivered.');
  expect((await (await request.get(`${admin}/state`)).json()).telegram).toBe(1);
});

test('budget: extend it from the inbox and the run finishes', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.getByTestId('nav-inbox').click();
  const card = page.locator('[data-testid=inbox-item][data-kind=budget]');
  await expect(card).toContainText(tr('gate.budget.cost'));
  await expect(card.getByTestId('inbox-run-link')).toHaveText(tr('inbox.run', { name: 'budget' }));
  await card.getByTestId('budget-usd').fill('1');
  await card.getByTestId('budget-extend').click();
  await expect(card).toHaveCount(0);
  await page.goto(`/#/runs/${st.keys.budget}`);
  await expect(timeline(page).getByText(tr('ev.budget.extended', { usd: '$1.00', tasks: 0, wall: '' }).trim())).toBeVisible();
  await expect(page.getByTestId('run-state')).toHaveAttribute('data-state', 'finished', { timeout: 15000 });
});

test('inbox: approve a plan without opening the run; the kernel refusing shows as an error', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto('/#/inbox');
  const plan = page.locator('[data-testid=inbox-item][data-kind=plan]');
  await expect(plan).toContainText(tr('inbox.plan', { n: 2 }));
  // budget.extend while not on a budget gate is still accepted by the kernel; a second
  // approval of the same plan is not: send it straight to the API to see the refusal path
  await plan.getByTestId('plan-approve').click();
  await expect(plan).toHaveCount(0);
  const again = await page.request.post(`/api/runs/${st.keys.live}/control`, { data: { op: 'approve_plan' } });
  expect(again.status()).toBe(409);
  expect((await again.json()).error).toBe('no plan is awaiting approval');
  await expect(page.getByTestId('inbox-badge')).toHaveText('1');
});

test('kill a task: it fails and what depends on it is canceled', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.live}`);
  await page.getByTestId('plan-approve').click();
  const engineer = page.locator('[data-testid=task-node][data-status=running]').filter({ hasText: 'engineer' });
  await engineer.click();
  page.once('dialog', (d) => d.accept());
  await page.getByTestId('task-kill').click();
  await expect(page.getByTestId('task-status')).toHaveText(tr('status.failed'));
  await expect(node(page, 't2')).toHaveAttribute('data-status', 'canceled');
});

test('the timeline filters by type and by the selected task', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.finished}`);
  const events = page.getByTestId('tl-event');
  await expect(events.first()).toBeVisible();
  const all = await events.count();
  await page.getByTestId('tl-filter').selectOption('costs');
  // the scripted agents report cost when their turn ends (no turn.usage events)
  await expect(page.locator('[data-testid=tl-event][data-type="turn.ended"]').first()).toBeVisible();
  await expect(page.locator('[data-testid=tl-event][data-type="swarm.finished"]')).toHaveCount(1);
  await expect(page.locator('[data-testid=tl-event][data-type="task.created"]')).toHaveCount(0);
  await page.getByTestId('tl-filter').selectOption('all');
  await expect(events).toHaveCount(all);
  await node(page, 't2').click();
  await expect(page).toHaveURL(new RegExp(`#/runs/${st.keys.finished}/t2$`));
  await page.getByTestId('tl-only-selected').check();
  const n = await events.count();
  expect(n).toBeLessThan(all);
  for (let i = 0; i < n; i++) await expect(events.nth(i).locator('button')).toHaveText('t2');
});

test('a task shows the transcript of each of its turns', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.finished}/t1`);
  await page.getByTestId('turn-button').first().click();
  const entries = page.getByTestId('transcript-entry');
  await expect(entries).toHaveCount(3);
  await expect(entries.nth(0)).toHaveAttribute('data-kind', 'tool_call');
  await expect(entries.nth(0)).toContainText('{"command":"ls"}');
  await expect(entries.nth(2)).toContainText('engineer turn 1: token=<REDACTED>');
  // a turn with no recorded transcript says so
  await page.goto(`/#/runs/${st.keys.interrupted}/t0`);
  await page.getByTestId('turn-button').first().click();
  await expect(page.getByTestId('transcript')).toContainText(tr('task.transcript.none'));
});

test('clicking the selected task again keeps its detail open', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.finished}`);
  await node(page, 't1').click();
  await expect(page.getByTestId('task-brief')).toHaveText('Write app.txt with the app.');
  await node(page, 't1').click();
  await expect(page.getByTestId('task-brief')).toHaveText('Write app.txt with the app.');
  await expect(page).toHaveURL(new RegExp(`/t1$`));
});

test('a run seeded from a repository shows where it started and the branch it is delivered on', async ({ page, request }) => {
  const st = await reset(request);
  await signIn(page);
  await page.goto(`/#/runs/${st.keys.finished}`);
  await expect(page.getByTestId('run-seed')).toHaveText('/home/dev/acme-app @ main (4f2a9c1e8b7d)');
  await expect(page.getByTestId('run-branch')).toHaveText('feat/tiny-app');
  await expect(page.getByTestId('run-repo')).toContainText(tr('run.branch.proposed'));
  await expect(page.getByTestId('run-delivered')).toHaveText('feat/tiny-app');
  await expect(page.getByTestId('timeline').getByText(tr('ev.workspace.delivered', { branch: 'feat/tiny-app' }))).toBeVisible();
  // the plan card of the live run names the branch before you approve
  await page.goto(`/#/runs/${st.keys.live}`);
  await expect(page.getByTestId('plan-branch')).toHaveText(tr('plan.branch', { branch: 'feat/tiny-app' }));
  await expect(page.getByTestId('run-delivered')).toHaveCount(0);
  // an unseeded run shows no repository line
  await page.goto(`/#/runs/${st.keys.budget}`);
  await expect(page.getByTestId('run-state')).toBeVisible();
  await expect(page.getByTestId('run-repo')).toHaveCount(0);
});
