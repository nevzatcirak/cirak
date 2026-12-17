// ADR-037 S3: a busy session is watch-only with the take-over text; the extension may WAIT for it (GET only, bounded) and, only after the session reads idle, offers the writer attach
// again through the same confirmation and the same re-check. It never interrupts, never releases, never answers a question.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { POLL_MS, MAX_POLLS, handleLink } from '../src/extension.ts';
import type { Deps, Settings } from '../src/extension.ts';
import { decide } from '../src/core.ts';

const NATIVE = 'ses_0123456789abcdefABCDEF';
const OC_QUERY = 'folder=%2Fsrv%2Fwork%2Fproj&harness=opencode&session=' + encodeURIComponent('opencode:' + NATIVE);
const UUID = '0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f';
const CL_QUERY = 'folder=%2Fsrv%2Fwork%2Fsite&harness=claudecode&session=' + encodeURIComponent('claudecode:' + UUID);
const STATE = 'http://127.0.0.1:7788/api/state';
const DETAIL = 'http://127.0.0.1:7788/api/state/session/claudecode/' + UUID;

const ocRow = (over: Record<string, unknown> = {}) => ({ harness: 'opencode', id: NATIVE, root: '/srv/work/proj', state: 'idle', guard: { held: false }, ...over });
const clRow = (over: Record<string, unknown> = {}) => ({ harness: 'claudecode', id: UUID, root: '/srv/work/site', state: 'idle', guard: { held: false }, ...over });
const list = (row: unknown) => ({ kind: 'list', sessions: [row] });
const detail = (word: string) => ({ kind: 'detail', session: { harness: 'claudecode', id: UUID }, human_holder: word });
const running = { state: 'running', current_execution: 'exec-1' };

// rig: lists are served one per list fetch (the last repeats), details one per detail fetch, and every call is recorded.
function rig(lists: unknown[], details: unknown[], opts: { choice?: 'detail' | 'wait' | undefined; confirm?: boolean; failListAt?: number; cancelAfter?: number; cancelInSleep?: number } = {}) {
  let cancelledInSleep = false;
  const calls: string[] = [];
  const progress: { title: string; reports: string[] }[] = [];
  const fetched: string[] = [];
  const sleeps: number[] = [];
  const terminals: unknown[] = [];
  const labelsSeen: string[][] = [];
  let l = 0;
  let d = 0;
  const settings: Settings = { consoleUrl: 'http://127.0.0.1:7788', opencodeBinary: '/opt/oc/opencode', opencodeUrl: 'http://127.0.0.1:4196', opencodeUsername: '', opencodePasswordFile: '', claudeBinary: '/usr/local/bin/claude', claudeConfigDir: '' };
  const deps: Deps = {
    settings: () => settings,
    fetchJson: async (url) => {
      fetched.push(url);
      if (url === STATE) {
        if (opts.failListAt !== undefined && l === opts.failListAt) throw new Error('down');
        return lists[Math.min(l++, lists.length - 1)];
      }
      return details[Math.min(d++, details.length - 1)];
    },
    files: { stat: () => ({ isFile: true, size: 1, mode: 0o100600, uid: 5 }), read: () => 'x', uid: () => 5 },
    confirm: async (m) => (calls.push('confirm:' + m), opts.confirm ?? true),
    choose: async (m, labels) => {
      calls.push('choose:' + m);
      labelsSeen.push(labels);
      return opts.choice === 'detail' ? labels[0] : opts.choice === 'wait' ? labels[1] : undefined;
    },
    // D71 DQ-C: the wait runs under a progress indicator the operator can cancel; cancelAfter cancels once that many progress messages were shown.
    progress: async (title, task) => {
      const p = { title, reports: [] as string[] };
      progress.push(p);
      calls.push('progress:' + title);
      return task(
        (m) => void p.reports.push(m),
        () => cancelledInSleep || (opts.cancelAfter !== undefined && p.reports.length >= opts.cancelAfter),
      );
    },
    // Review #1135 (the unbounded-wait mutant hung the suite): a wait that goes past 120 pauses (twice the ADR's 60, written out here and not taken from the
    // module, so a mutated constant cannot move this guard) fails the test at once instead of never ending.
    sleep: async (ms) => {
      sleeps.push(ms);
      if (opts.cancelInSleep !== undefined && sleeps.length === opts.cancelInSleep) cancelledInSleep = true; // the operator presses Cancel during this pause
      if (sleeps.length > 120) throw new Error('the wait is not bounded: ' + sleeps.length + ' pauses');
    },
    error: (m) => void calls.push('error:' + m),
    openExternal: (u) => void calls.push('open:' + u),
    createTerminal: (o) => (terminals.push(o), { show: () => void calls.push('show') }),
  };
  return { deps, calls, fetched, sleeps, terminals, labelsSeen, progress };
}

test('the poll interval and its bound are fixed: 5 s, 60 polls (5 minutes), never an unbounded loop', () => {
  assert.equal(POLL_MS, 5000);
  assert.equal(MAX_POLLS, 60);
});

test('a busy session offers exactly two choices; the detail view opens nothing else; no writer, no confirmation', async () => {
  for (const [query, rows] of [[OC_QUERY, [list(ocRow(running))]], [CL_QUERY, [list(clRow(running))]]] as const) {
    const r = rig([...rows], [detail('none')], { choice: 'detail' });
    await handleLink(r.deps, query);
    assert.deepEqual(r.labelsSeen, [['Open the session detail', 'Tell me when it is idle']]);
    assert.equal(r.terminals.length, 0);
    assert.ok(!r.calls.some((c) => c.startsWith('confirm:')));
    assert.ok(r.calls.some((c) => c.startsWith('open:http://127.0.0.1:7788/session/')));
    assert.equal(r.sleeps.length, 0, 'it waited without being asked to');
  }
});

test('waiting: the extension polls the console with GET only, and only after the session reads idle does it ask for the writer confirmation', async () => {
  const r = rig([list(ocRow(running)), list(ocRow(running)), list(ocRow(running)), list(ocRow()), list(ocRow()), list(ocRow())], [detail('none')], { choice: 'wait' });
  await handleLink(r.deps, OC_QUERY);
  assert.deepEqual(r.sleeps, [POLL_MS, POLL_MS, POLL_MS], 'one sleep before each poll');
  assert.ok(r.fetched.every((u) => u === STATE), 'a request other than the list: ' + r.fetched.join());
  const confirmAt = r.calls.findIndex((c) => c.startsWith('confirm:'));
  assert.ok(confirmAt > 0 && r.calls.indexOf('show') > confirmAt, 'the terminal opened before the confirmation');
  assert.equal(r.terminals.length, 1);
  assert.deepEqual((r.terminals[0] as { shellArgs: string[] }).shellArgs, ['attach', 'http://127.0.0.1:4196', '--session', NATIVE]);
});

test('waiting: a confirmation that is declined opens nothing', async () => {
  const r = rig([list(ocRow(running)), list(ocRow())], [detail('none')], { choice: 'wait', confirm: false });
  await handleLink(r.deps, OC_QUERY);
  assert.equal(r.terminals.length, 0);
});

test('waiting: a session that stays busy is given up after the bound, and nothing is opened or asked', async () => {
  const r = rig([list(ocRow(running))], [detail('none')], { choice: 'wait' });
  await handleLink(r.deps, OC_QUERY);
  assert.equal(r.sleeps.length, MAX_POLLS);
  assert.equal(r.terminals.length, 0);
  assert.ok(!r.calls.some((c) => c.startsWith('confirm:')));
  assert.match(r.calls.find((c) => c.startsWith('error:')) ?? '', /still busy/);
});

test('waiting: a console that cannot be read, or a directory that changes, ends the wait with nothing opened', async () => {
  const down = rig([list(ocRow(running)), list(ocRow(running))], [detail('none')], { choice: 'wait', failListAt: 1 });
  await handleLink(down.deps, OC_QUERY);
  assert.equal(down.terminals.length, 0);
  assert.ok(down.calls.some((c) => c.startsWith('error:')));
  assert.equal(down.sleeps.length, 1, 'the wait went on after the console failed');
  const moved = rig([list(ocRow(running)), list(ocRow({ root: '/srv/work/proj' })), list(ocRow({ root: '/srv/work/other' }))], [detail('none')], { choice: 'wait' });
  await handleLink(moved.deps, OC_QUERY);
  assert.equal(moved.terminals.length, 0);
});

test('waiting: the idle is checked once more before the terminal opens (a prompt that arrived meanwhile blocks it)', async () => {
  const r = rig([list(ocRow(running)), list(ocRow()), list(ocRow(running))], [detail('none')], { choice: 'wait' });
  await handleLink(r.deps, OC_QUERY);
  assert.equal(r.terminals.length, 0);
});

test('Claude: waiting also needs the scan word none; a holder keeps the wait going, an unknown scan never becomes an attach', async () => {
  const r = rig([list(clRow(running)), list(clRow()), list(clRow()), list(clRow()), list(clRow())], [detail('found'), detail('none')], { choice: 'wait' });
  await handleLink(r.deps, CL_QUERY);
  assert.equal(r.terminals.length, 1);
  assert.ok(r.fetched.every((u) => u === STATE || u === DETAIL), r.fetched.join());
  assert.deepEqual((r.terminals[0] as { shellArgs: string[] }).shellArgs, ['--resume', UUID]);
  // D71 DQ-B: an unknown scan cannot resolve by waiting, so no wait is offered for it (only the detail view), and it never becomes an attach
  const u = rig([list(clRow())], [detail('unknown')], { choice: 'wait' });
  await handleLink(u.deps, CL_QUERY);
  assert.equal(u.terminals.length, 0);
  assert.deepEqual(u.labelsSeen, [['Open the session detail']]);
  assert.equal(u.sleeps.length, 0, 'a wait ran for a decision that can never resolve');
});

test('a session that waits for an answer is busy: its own take-over text, never an attach, never a release or an interrupt', async () => {
  const d = decide({ harness: 'claudecode', id: UUID, root: '/srv/work/site', state: 'waiting_for_input', guard: { held: false }, currentExecution: '' });
  assert.ok(d.kind === 'watch');
  const text = d.kind === 'watch' ? d.banner + ' ' + d.takeover.join(' ') : '';
  assert.match(text, /question/i);
  assert.match(text, /answer/i);
  assert.match(text, /never answers/i);
  assert.doesNotMatch(text, /release-guard|interrupt_execution/);
  const r = rig([list(clRow({ state: 'waiting_for_input' }))], [detail('none')], { choice: 'detail' });
  await handleLink(r.deps, CL_QUERY);
  assert.equal(r.terminals.length, 0);
  assert.ok(!r.calls.some((c) => c.startsWith('confirm:')));
  assert.deepEqual(r.fetched, [STATE], 'the scan was asked for a session that is already busy');
});

test('an unknown OpenCode session offers only the release-guard text, never an interrupt, in the wait view too', async () => {
  const r = rig([list(ocRow({ state: 'unknown', guard: { held: true } }))], [detail('none')], { choice: undefined });
  await handleLink(r.deps, OC_QUERY);
  const banner = r.calls.find((c) => c.startsWith('choose:')) ?? '';
  assert.match(banner, /release-guard/);
  assert.doesNotMatch(banner, /interrupt_execution/);
  assert.equal(r.terminals.length, 0);
});

test('the extension reaches the console through GET reads only: its dependencies have no write-capable member', () => {
  const r = rig([list(ocRow())], [detail('none')]);
  assert.deepEqual(Object.keys(r.deps).sort(), ['choose', 'confirm', 'createTerminal', 'error', 'fetchJson', 'files', 'openExternal', 'progress', 'settings', 'sleep']);
});

// D71 DQ-B: a decision that can never resolve by waiting (state unknown: only the operator's release-guard changes it; scan unknown: the scan is off or unavailable)
// offers only the detail view. A decision that can resolve (running, a permission or a question waiting, another claude holding it) still offers both.
test('DQ-B: an unknown state or an unknown scan offers only the detail view; a busy or held session still offers the wait', async () => {
  const unknownState = rig([list(ocRow({ state: 'unknown', guard: { held: true } }))], [detail('none')], { choice: 'wait' });
  await handleLink(unknownState.deps, OC_QUERY);
  assert.deepEqual(unknownState.labelsSeen, [['Open the session detail']]);
  assert.equal(unknownState.sleeps.length, 0);
  assert.equal(unknownState.terminals.length, 0);
  const unknownScan = rig([list(clRow())], [detail('unknown')], { choice: 'detail' });
  await handleLink(unknownScan.deps, CL_QUERY);
  assert.deepEqual(unknownScan.labelsSeen, [['Open the session detail']]);
  assert.ok(unknownScan.calls.some((c) => c.startsWith('open:')), 'the detail view was not opened');
  for (const [query, rows, dets] of [
    [OC_QUERY, [list(ocRow(running))], [detail('none')]],
    [OC_QUERY, [list(ocRow({ state: 'waiting_for_permission', current_execution: 'exec-1' }))], [detail('none')]],
    [CL_QUERY, [list(clRow({ state: 'waiting_for_input' }))], [detail('none')]],
    [CL_QUERY, [list(clRow())], [detail('found')]],
  ] as const) {
    const r = rig([...rows], [...dets], { choice: undefined });
    await handleLink(r.deps, query);
    assert.deepEqual(r.labelsSeen, [['Open the session detail', 'Tell me when it is idle']], query + ' ' + JSON.stringify(rows));
  }
});

test('DQ-B: a wait that reaches a decision that can never resolve ends there, with nothing opened', async () => {
  const oc = rig([list(ocRow(running)), list(ocRow({ state: 'unknown', guard: { held: true } }))], [detail('none')], { choice: 'wait' });
  await handleLink(oc.deps, OC_QUERY);
  assert.equal(oc.sleeps.length, 1, 'the wait went on after the state became unknown');
  assert.equal(oc.terminals.length, 0);
  assert.ok(!oc.calls.some((c) => c.startsWith('confirm:')));
  assert.match(oc.calls.find((c) => c.startsWith('error:')) ?? '', /cannot become attachable by waiting/);
  const cl = rig([list(clRow(running)), list(clRow())], [detail('unknown')], { choice: 'wait' });
  await handleLink(cl.deps, CL_QUERY);
  assert.equal(cl.sleeps.length, 1, 'the wait went on after the scan became unknown');
  assert.equal(cl.terminals.length, 0);
});

// D71 DQ-C: the wait shows its progress and can be cancelled. A cancelled wait makes no further request, opens nothing, asks nothing and shows no error.
test('DQ-C: the wait runs under a cancellable progress indicator that counts the checks', async () => {
  const r = rig([list(ocRow(running)), list(ocRow(running)), list(ocRow())], [detail('none')], { choice: 'wait' });
  await handleLink(r.deps, OC_QUERY);
  assert.equal(r.progress.length, 1, 'no progress indicator for the wait');
  assert.match(r.progress[0].title, new RegExp(NATIVE));
  assert.deepEqual(
    r.progress[0].reports.map((m) => m.split(':')[0]),
    ['check 1 of ' + MAX_POLLS, 'check 2 of ' + MAX_POLLS],
    'one progress message per check: ' + r.progress[0].reports.join(' | '),
  );
  assert.match(r.progress[0].reports[0], /about 5 minutes left/);
  assert.equal(r.terminals.length, 1);
  const quiet = rig([list(ocRow(running))], [detail('none')], { choice: 'detail' });
  await handleLink(quiet.deps, OC_QUERY);
  assert.equal(quiet.progress.length, 0, 'a progress indicator without a wait');
});

test('DQ-C: cancelling the wait stops it at once: no further request, nothing opened or asked, no error', async () => {
  const r = rig([list(ocRow(running))], [detail('none')], { choice: 'wait', cancelAfter: 2 });
  await handleLink(r.deps, OC_QUERY);
  const listReads = r.fetched.filter((u) => u === STATE).length;
  assert.equal(listReads, 3, 'the first read and two checks, then nothing: ' + listReads);
  assert.ok(r.sleeps.length <= 2, 'it slept after the cancel: ' + r.sleeps.length);
  assert.equal(r.terminals.length, 0);
  assert.ok(!r.calls.some((c) => c.startsWith('confirm:') || c.startsWith('error:') || c.startsWith('open:')), r.calls.join('\n'));
  // a Cancel pressed DURING a pause: the read that pause was waiting for is not made
  const during = rig([list(ocRow(running))], [detail('none')], { choice: 'wait', cancelInSleep: 2 });
  await handleLink(during.deps, OC_QUERY);
  assert.equal(during.fetched.filter((u) => u === STATE).length, 2, 'a read was made after the Cancel: ' + during.fetched.length);
  assert.equal(during.sleeps.length, 2);
  assert.ok(!during.calls.some((c) => c.startsWith('error:') || c.startsWith('confirm:')), during.calls.join('\n'));
  const before = rig([list(ocRow(running))], [detail('none')], { choice: 'wait', cancelAfter: 0 });
  await handleLink(before.deps, OC_QUERY);
  assert.equal(before.sleeps.length, 0, 'a wait cancelled before its first pause still paused');
  assert.equal(before.fetched.length, 1);
});
