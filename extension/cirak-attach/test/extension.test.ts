// ADR-037 S1: the glue's flow with a fake VS Code. Every call the extension makes is recorded; a test asserts what must (and must not) happen.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { handleLink } from '../src/extension.ts';
import type { Deps } from '../src/extension.ts';

const NATIVE = 'ses_0123456789abcdefABCDEF';
const SES = 'opencode:' + NATIVE;
const QUERY = 'folder=%2Fsrv%2Fwork%2Fproj&harness=opencode&session=' + encodeURIComponent(SES);

function row(over: Record<string, unknown> = {}) {
  return { harness: 'opencode', id: NATIVE, root: '/srv/work/proj', state: 'idle', guard: { held: false }, ...over };
}

function fake(states: unknown[], opts: { confirm?: boolean; detail?: boolean; fetchFails?: boolean; password?: string } = {}) {
  const calls: string[] = [];
  const fetched: string[] = [];
  const terminals: unknown[] = [];
  let n = 0;
  const deps: Deps = {
    settings: () => ({ consoleUrl: 'http://127.0.0.1:7788', opencodeBinary: '/opt/oc/opencode', opencodeUrl: 'http://127.0.0.1:4196', opencodeUsername: '', opencodePasswordFile: opts.password === undefined ? '' : '/etc/cirak/pw' }),
    fetchJson: async (url) => {
      fetched.push(url);
      if (opts.fetchFails) throw new Error('down');
      return states[Math.min(n++, states.length - 1)];
    },
    files: { stat: () => ({ isFile: true, size: 9, mode: 0o100600, uid: 5 }), read: () => (opts.password ?? '') + '\n', uid: () => 5 },
    confirm: async (m) => (calls.push('confirm:' + m), opts.confirm ?? true),
    choose: async (m, labels) => (calls.push('inform:' + m), opts.detail ? labels[0] : undefined),
    sleep: async () => {},
    error: (m) => void calls.push('error:' + m),
    openExternal: (u) => void calls.push('open:' + u),
    createTerminal: (o) => (terminals.push(o), { show: () => void calls.push('show') }),
  };
  return { deps, calls, fetched, terminals };
}

const idle = { kind: 'list', sessions: [row()] };
const running = { kind: 'list', sessions: [row({ state: 'running', current_execution: 'exec-1' })] };
const unknown = { kind: 'list', sessions: [row({ state: 'unknown', guard: { held: true } })] };

test('an idle session is attached only after the confirmation, with the exact closed options', async () => {
  const f = fake([idle, idle], { password: 'pw-sentinel' });
  await handleLink(f.deps, QUERY);
  assert.equal(f.terminals.length, 1);
  assert.deepEqual(f.terminals[0], {
    name: 'OpenCode ' + NATIVE,
    shellPath: '/opt/oc/opencode',
    shellArgs: ['attach', 'http://127.0.0.1:4196', '--session', NATIVE],
    cwd: '/srv/work/proj',
    env: { OPENCODE_SERVER_PASSWORD: 'pw-sentinel' },
  });
  assert.ok(f.calls.findIndex((c) => c.startsWith('confirm:')) < f.calls.indexOf('show'), 'the terminal opened before the confirmation');
  assert.ok(!JSON.stringify(f.calls).includes('pw-sentinel'), 'the password reached a message');
});

test('a bare link never opens a writer: declining the confirmation opens nothing', async () => {
  const f = fake([idle, idle], { confirm: false });
  await handleLink(f.deps, QUERY);
  assert.equal(f.terminals.length, 0);
  assert.equal(f.fetched.length, 1, 'no second lookup after a refusal');
});

test('a busy session never opens the native client; it offers only the console detail and the take-over text', async () => {
  for (const state of [running, unknown]) {
    const f = fake([state, state], { detail: true });
    await handleLink(f.deps, QUERY);
    assert.equal(f.terminals.length, 0);
    assert.ok(!f.calls.some((c) => c.startsWith('confirm:')), 'a busy session asked for the writer confirmation');
    assert.deepEqual(f.calls.filter((c) => c.startsWith('open:')), ['open:http://127.0.0.1:7788/session/opencode/' + NATIVE]);
  }
  const f = fake([unknown]);
  await handleLink(f.deps, QUERY);
  const banner = f.calls.find((c) => c.startsWith('inform:')) ?? '';
  assert.match(banner, /release-guard/);
  assert.doesNotMatch(banner, /interrupt_execution/);
});

test('the idle check is re-run before the terminal opens: a run that started meanwhile blocks the attach', async () => {
  const f = fake([idle, running]);
  await handleLink(f.deps, QUERY);
  assert.equal(f.terminals.length, 0);
  assert.equal(f.fetched.length, 2);
  assert.ok(f.calls.some((c) => c.startsWith('inform:')));
});

test('the directory is re-checked against the list: a changed directory opens nothing', async () => {
  const moved = { kind: 'list', sessions: [row({ root: '/srv/work/other' })] };
  const f = fake([idle, moved]);
  await handleLink(f.deps, QUERY);
  assert.equal(f.terminals.length, 0);
  assert.ok(f.calls.some((c) => c.startsWith('error:')));
});

test('fail closed: an unreachable console, a session not in the list or a forged link opens nothing', async () => {
  const down = fake([idle], { fetchFails: true });
  await handleLink(down.deps, QUERY);
  assert.equal(down.terminals.length, 0);
  assert.ok(down.calls.some((c) => c.startsWith('error:')));

  const absent = fake([{ kind: 'list', sessions: [] }]);
  await handleLink(absent.deps, QUERY);
  assert.equal(absent.terminals.length, 0);

  const forged = fake([idle]);
  await handleLink(forged.deps, 'folder=%2Fsrv%2Fwork%2Fproj&harness=opencode&session=opencode%3Ases_x%3Brm');
  assert.equal(forged.terminals.length, 0);
  assert.equal(forged.fetched.length, 0, 'a forged link reached the console');
});

test('a bad password file or settings open nothing', async () => {
  const f = fake([idle, idle], { password: 'x' });
  f.deps.files = { stat: () => ({ isFile: true, size: 2, mode: 0o100644, uid: 5 }), read: () => 'x\n', uid: () => 5 };
  await handleLink(f.deps, QUERY);
  assert.equal(f.terminals.length, 0);
  const g = fake([idle, idle]);
  g.deps.settings = () => ({ consoleUrl: 'http://127.0.0.1:7788', opencodeBinary: '', opencodeUrl: 'http://127.0.0.1:4196', opencodeUsername: '', opencodePasswordFile: '' });
  await handleLink(g.deps, QUERY);
  assert.equal(g.terminals.length, 0);
  const h = fake([idle]);
  h.deps.settings = () => ({ consoleUrl: 'http://evil.test', opencodeBinary: '/opt/oc/opencode', opencodeUrl: 'http://127.0.0.1:4196', opencodeUsername: '', opencodePasswordFile: '' });
  await handleLink(h.deps, QUERY);
  assert.equal(h.fetched.length, 0, 'a non-loopback console URL was contacted');
});

test('the extension only reads: every request is a GET of the console list, and no interrupt or release exists to call', async () => {
  const f = fake([idle, idle]);
  await handleLink(f.deps, QUERY);
  assert.ok(f.fetched.every((u) => u === 'http://127.0.0.1:7788/api/state'), f.fetched.join());
  const keys = Object.keys(f.deps).sort();
  assert.deepEqual(keys, ['choose', 'confirm', 'createTerminal', 'error', 'fetchJson', 'files', 'openExternal', 'settings', 'sleep']);
});

test('source guard: no shell, no sendText, no child process, no write method, no literal server URL in the attach path', () => {
  const dir = new URL('../src/', import.meta.url);
  for (const name of readdirSync(dir).filter((n) => n.endsWith('.ts'))) {
    const code = readFileSync(new URL(name, dir), 'utf8')
      .split('\n')
      .filter((l) => !l.trim().startsWith('//'))
      .join('\n');
    for (const bad of [/sendText/, /child_process/, /\bspawn\b/, /\bexecSync\b/, /\.exec\(/, /\beval\(/, /new Function/, /method:\s*'(POST|PUT|PATCH|DELETE)'/i, /https?:\/\/(127\.0\.0\.1|localhost|\[::1\])/, /\bOPENCODE_SERVER_PASSWORD\b.*shellArgs/, /--password/, /\bshell:\s*true/]) {
      assert.doesNotMatch(code, bad, name + ' matches ' + bad);
    }
  }
});
