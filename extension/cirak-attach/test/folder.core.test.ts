// ATTACH-V2 (task #1201, D72 items 1 and 2): the pure rules of the folder session picker and of the dashboard socket setting.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { checkConsoleSocket, consoleEndpoint, planFolder, sessionsInFolder } from '../src/core.ts';
import type { Decision } from '../src/core.ts';

const OC = 'ses_0123456789abcdefABCDEF';
const UUID = '0b1c2d3e-4f50-4617-8899-aabbccddeeff';
const DIR = '/srv/work/proj';

function row(over: Record<string, unknown> = {}) {
  return { harness: 'opencode', id: OC, root: DIR, state: 'idle', guard: { held: false }, ...over };
}

test('the console endpoint is exactly one of consoleUrl and consoleSocket', () => {
  assert.deepEqual(consoleEndpoint('http://127.0.0.1:7788', ''), { ok: true, value: { kind: 'url', base: 'http://127.0.0.1:7788' } });
  assert.deepEqual(consoleEndpoint('', '/run/cirak/dash/dashboard.sock'), { ok: true, value: { kind: 'socket', path: '/run/cirak/dash/dashboard.sock' } });
  const both = consoleEndpoint('http://127.0.0.1:7788', '/run/cirak/dash/dashboard.sock');
  assert.equal(both.ok, false);
  assert.match(!both.ok ? both.reason : '', /exactly one/);
  const none = consoleEndpoint('', '');
  assert.equal(none.ok, false);
  for (const bad of ['relative.sock', '/run/../x.sock', '/run/x.sock/', '/', '/run/a\nb.sock', '/run//x.sock']) {
    assert.equal(consoleEndpoint('', bad).ok, false, bad);
  }
  assert.equal(consoleEndpoint('http://example.com', '').ok, false, 'a non-loopback consoleUrl is still refused');
  assert.equal(consoleEndpoint(undefined as unknown as string, undefined as unknown as string).ok, false);
});

test('the dashboard socket must look like the Bridge makes it: a socket of this user, 0600, in a 0700 directory of this user, no link', () => {
  const sock = { isSocket: true, isSymlink: false, mode: 0o140600, uid: 7 };
  const dir = { isDirectory: true, isSymlink: false, mode: 0o40700, uid: 7 };
  assert.deepEqual(checkConsoleSocket(sock, dir, 7), { ok: true, value: true });
  const bad: [string, typeof sock, typeof dir][] = [
    ['wrong owner', { ...sock, uid: 8 }, dir],
    ['group bits', { ...sock, mode: 0o140660 }, dir],
    ['other bits', { ...sock, mode: 0o140606 }, dir],
    ['not a socket', { ...sock, isSocket: false, mode: 0o100600 }, dir],
    ['a link', { ...sock, isSymlink: true }, dir],
    ['setuid bit', { ...sock, mode: 0o144600 }, dir],
    ['directory of another user', sock, { ...dir, uid: 0 }],
    ['directory 0750', sock, { ...dir, mode: 0o40750 }],
    ['directory 0711', sock, { ...dir, mode: 0o40711 }],
    ['directory is a link', sock, { ...dir, isSymlink: true }],
    ['directory is no directory', sock, { ...dir, isDirectory: false }],
  ];
  for (const [name, s, d] of bad) {
    const r = checkConsoleSocket(s, d, 7);
    assert.equal(r.ok, false, name);
    assert.match(!r.ok ? r.reason : '', /cirakAttach\.consoleSocket/, name);
  }
  assert.equal(checkConsoleSocket(sock, dir, -1).ok, false, 'an unknown uid of this process never matches');
});

test('sessionsInFolder lists the sessions whose directory is the folder byte for byte, with links built from the list', () => {
  const state = {
    kind: 'list',
    sessions: [
      row(),
      row({ harness: 'claudecode', id: UUID, state: 'running', current_execution: 'e1' }),
      row({ id: 'ses_other', root: '/srv/work/other' }),
      row({ id: 'ses_trailing', root: DIR + '/' }),
      row({ id: 'ses_child', root: DIR + '/sub' }),
      row({ id: 'ses_archived', archived: true }),
    ],
  };
  const r = sessionsInFolder(state, DIR);
  assert.ok(r.ok);
  if (!r.ok) return;
  assert.equal(r.value.truncated, false);
  assert.deepEqual(
    r.value.candidates.map((c) => c.link),
    [
      { folder: DIR, harness: 'opencode', session: 'opencode:' + OC },
      { folder: DIR, harness: 'claudecode', session: 'claudecode:' + UUID },
    ],
  );
  assert.equal(r.value.candidates[1].session.state, 'running');
  assert.equal(r.value.candidates[1].session.currentExecution, 'e1');
});

test('sessionsInFolder is strict: hostile JSON is refused, odd rows are skipped, nothing is guessed', () => {
  for (const bad of [null, 'x', 42, [], { kind: 'detail', sessions: [] }, { kind: 'list' }, { kind: 'list', sessions: {} }, { kind: 'list', sessions: 'x' }]) {
    assert.equal(sessionsInFolder(bad, DIR).ok, false, JSON.stringify(bad));
  }
  const odd = {
    kind: 'list',
    sessions: [
      null,
      7,
      'row',
      row({ harness: 'shell' }),
      row({ id: 'ses_bad-char' }),
      row({ id: 42 }),
      row({ harness: 'claudecode', id: UUID.toUpperCase() }),
      row({ harness: 'claudecode', id: 'ses_x' }),
      row({ root: 7 }),
      Object.assign(Object.create({ root: DIR }), { harness: 'opencode', id: OC, state: 'idle', guard: { held: false } }),
    ],
  };
  const r = sessionsInFolder(odd, DIR);
  assert.ok(r.ok);
  assert.deepEqual(r.ok ? r.value.candidates : null, []);
  // a missing guard reads held (fail closed), a missing state reads unknown
  const g = sessionsInFolder({ kind: 'list', sessions: [{ harness: 'opencode', id: OC, root: DIR }] }, DIR);
  assert.ok(g.ok);
  if (g.ok) {
    assert.equal(g.value.candidates[0].session.guard.held, true);
    assert.equal(g.value.candidates[0].session.state, 'unknown');
  }
  assert.equal(sessionsInFolder({ kind: 'list', sessions: [] }, 'relative').ok, false, 'the folder itself must be an absolute clean path');
  assert.equal(sessionsInFolder({ kind: 'list', sessions: new Array(20001).fill(row()) }, DIR).ok, false, 'a list beyond the bound is refused');
});

test('sessionsInFolder reports a truncated list (the dashboard sends a non-empty string)', () => {
  for (const t of ['showing 500 of 900', true]) {
    const r = sessionsInFolder({ kind: 'list', truncated: t, sessions: [] }, DIR);
    assert.ok(r.ok && r.value.truncated, String(t));
  }
  const r = sessionsInFolder({ kind: 'list', truncated: '', sessions: [] }, DIR);
  assert.ok(r.ok && !r.value.truncated);
});

const ATTACH: Decision = { kind: 'attach' };
const BUSY: Decision = { kind: 'watch', banner: 'busy', takeover: [], wait: true };
const c = (id: string) => ({ link: { folder: DIR, harness: 'opencode', session: 'opencode:' + id }, session: { harness: 'opencode', id, root: DIR, state: 'idle', guard: { held: false }, currentExecution: '' } });

test('planFolder: one idle is offered, several idle are picked, busy only is watch-only, none is nothing', () => {
  assert.deepEqual(planFolder([]), { kind: 'none' });
  const a = c('ses_a');
  const b = c('ses_b');
  const z = c('ses_z');
  assert.deepEqual(planFolder([{ c: a, decision: ATTACH }]), { kind: 'offer', c: a });
  assert.deepEqual(planFolder([{ c: a, decision: ATTACH }, { c: z, decision: BUSY }]), { kind: 'offer', c: a }, 'exactly one idle is offered directly (D72 1)');
  assert.deepEqual(planFolder([{ c: a, decision: ATTACH }, { c: b, decision: ATTACH }, { c: z, decision: BUSY }]), { kind: 'pick', list: [a, b] });
  assert.deepEqual(planFolder([{ c: z, decision: BUSY }]), { kind: 'watch', c: z });
  assert.deepEqual(planFolder([{ c: z, decision: BUSY }, { c: b, decision: BUSY }]), { kind: 'pick', list: [z, b] });
});
