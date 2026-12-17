// ADR-037 S2: the glue's flow for a Claude Code link, with a fake VS Code. Every call is recorded; a test asserts what must (and must not) happen.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { handleLink } from '../src/extension.ts';
import type { Deps, Settings } from '../src/extension.ts';

const UUID = '0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f';
const SES = 'claudecode:' + UUID;
const QUERY = 'folder=%2Fsrv%2Fwork%2Fsite&harness=claudecode&session=' + encodeURIComponent(SES);
const STATE = 'http://127.0.0.1:7788/api/state';
const DETAIL = 'http://127.0.0.1:7788/api/state/session/claudecode/' + UUID;

function row(over: Record<string, unknown> = {}) {
  return { harness: 'claudecode', id: UUID, root: '/srv/work/site', state: 'idle', guard: { held: false }, ...over };
}
const list = (over: Record<string, unknown> = {}) => ({ kind: 'list', sessions: [row(over)] });
const detail = (word?: unknown, session: Record<string, unknown> = {}) => ({ kind: 'detail', session: { harness: 'claudecode', id: UUID, ...session }, ...(word === undefined ? {} : { human_holder: word }) });

// fake serves the list answers and the detail answers in order (the last repeats), and records every URL.
function fake(lists: unknown[], details: unknown[], opts: { confirm?: boolean; open?: boolean; settings?: Partial<Settings>; detailFails?: boolean } = {}) {
  const calls: string[] = [];
  const fetched: string[] = [];
  const terminals: unknown[] = [];
  let l = 0;
  let d = 0;
  const settings: Settings = { consoleUrl: 'http://127.0.0.1:7788', opencodeBinary: '', opencodeUrl: '', opencodeUsername: '', opencodePasswordFile: '', claudeBinary: '/usr/local/bin/claude', claudeConfigDir: '', ...opts.settings };
  const deps: Deps = {
    settings: () => settings,
    fetchJson: async (url) => {
      fetched.push(url);
      if (url === STATE) return lists[Math.min(l++, lists.length - 1)];
      if (opts.detailFails) throw new Error('down');
      return details[Math.min(d++, details.length - 1)];
    },
    files: { stat: () => ({ isFile: true, size: 1, mode: 0o100600, uid: 5 }), read: () => 'x', uid: () => 5 },
    confirm: async (m) => (calls.push('confirm:' + m), opts.confirm ?? true),
    choose: async (m, labels) => (calls.push('inform:' + m), opts.open ? labels[0] : undefined),
    sleep: async () => {},
    error: (m) => void calls.push('error:' + m),
    openExternal: (u) => void calls.push('open:' + u),
    createTerminal: (o) => (terminals.push(o), { show: () => void calls.push('show') }),
  };
  return { deps, calls, fetched, terminals };
}

test('an idle session that no other claude holds is attached only after the confirmation, with the exact closed options', async () => {
  const f = fake([list(), list()], [detail('none'), detail('none')]);
  await handleLink(f.deps, QUERY);
  assert.deepEqual(f.terminals, [{ name: 'Claude ' + UUID, shellPath: '/usr/local/bin/claude', shellArgs: ['--resume', UUID], cwd: '/srv/work/site', env: {} }]);
  assert.ok(f.calls.findIndex((c) => c.startsWith('confirm:')) < f.calls.indexOf('show'), 'the terminal opened before the confirmation');
  assert.match(f.calls.find((c) => c.startsWith('confirm:')) ?? '', /claudecode/);
});

test('CLAUDE_CONFIG_DIR is the configured one, set only when configured, and never from the link', async () => {
  const hostile = QUERY + '&claude_config_dir=%2Ftmp%2Fevil&CLAUDE_CONFIG_DIR=%2Ftmp%2Fevil&cwd=%2Fetc';
  const plain = fake([list(), list()], [detail('none')]);
  await handleLink(plain.deps, hostile);
  assert.deepEqual((plain.terminals[0] as { env: unknown }).env, {});
  const worker = fake([list(), list()], [detail('none')], { settings: { claudeConfigDir: '/var/lib/cirak/claude-worker/a' } });
  await handleLink(worker.deps, hostile);
  assert.deepEqual((worker.terminals[0] as { env: unknown }).env, { CLAUDE_CONFIG_DIR: '/var/lib/cirak/claude-worker/a' });
  assert.equal((worker.terminals[0] as { cwd: string }).cwd, '/srv/work/site', 'cwd is the listed directory, not the link text');
});

test('a holder, an unknown scan or no scan at all: watch-only, no confirmation, no terminal', async () => {
  for (const [name, d] of [['a holder', detail('found')], ['an unknown scan', detail('unknown')], ['no word (a Bridge without the scan)', detail()], ['an odd word', detail('maybe')], ['another session', detail('none', { id: '00000000-0000-4000-8000-000000000009' })]] as [string, unknown][]) {
    const f = fake([list(), list()], [d], { open: true });
    await handleLink(f.deps, QUERY);
    assert.equal(f.terminals.length, 0, name);
    assert.ok(!f.calls.some((c) => c.startsWith('confirm:')), name + ' asked for the writer confirmation');
    assert.deepEqual(f.calls.filter((c) => c.startsWith('open:')), ['open:http://127.0.0.1:7788/session/claudecode/' + UUID], name);
    assert.match(f.calls.find((c) => c.startsWith('inform:')) ?? '', /withheld/, name);
  }
  const down = fake([list()], [], { detailFails: true });
  await handleLink(down.deps, QUERY);
  assert.equal(down.terminals.length, 0, 'an unreadable scan word');
  assert.ok(down.calls.some((c) => c.startsWith('inform:')));
});

test('a busy session is watch-only and the scan is not even asked', async () => {
  for (const state of [{ state: 'running', current_execution: 'e1' }, { state: 'unknown', guard: { held: true } }, { state: 'waiting_for_permission', current_execution: 'e1' }]) {
    const f = fake([list(state)], [detail('none')]);
    await handleLink(f.deps, QUERY);
    assert.equal(f.terminals.length, 0);
    assert.deepEqual(f.fetched, [STATE], 'the scan word was read for a busy session');
  }
});

test('both checks are re-run before the terminal opens: a holder that appeared meanwhile, a run that started, or a moved directory open nothing', async () => {
  const late = fake([list(), list()], [detail('none'), detail('found')]);
  await handleLink(late.deps, QUERY);
  assert.equal(late.terminals.length, 0);
  assert.deepEqual(late.fetched, [STATE, DETAIL, STATE, DETAIL]);
  const run = fake([list(), list({ state: 'running', current_execution: 'e1' })], [detail('none')]);
  await handleLink(run.deps, QUERY);
  assert.equal(run.terminals.length, 0);
  const moved = fake([list(), list({ root: '/srv/work/other' })], [detail('none')]);
  await handleLink(moved.deps, QUERY);
  assert.equal(moved.terminals.length, 0);
  assert.ok(moved.calls.some((c) => c.startsWith('error:')));
});

test('a bare link never opens a writer: declining opens nothing and asks no second time', async () => {
  const f = fake([list(), list()], [detail('none')], { confirm: false });
  await handleLink(f.deps, QUERY);
  assert.equal(f.terminals.length, 0);
  assert.deepEqual(f.fetched, [STATE, DETAIL]);
});

test('fail closed: a bad Claude setting, an unreachable console or a forged link opens nothing', async () => {
  for (const s of [{ claudeBinary: '' }, { claudeBinary: 'claude' }, { claudeConfigDir: 'relative' }, { claudeConfigDir: '/a/../b' }]) {
    const f = fake([list(), list()], [detail('none')], { settings: s });
    await handleLink(f.deps, QUERY);
    assert.equal(f.terminals.length, 0, JSON.stringify(s));
    assert.ok(!f.calls.some((c) => c.startsWith('confirm:')), 'a bad setting still asked for the confirmation: ' + JSON.stringify(s));
    assert.ok(f.calls.some((c) => c.startsWith('error:')));
  }
  const evil = fake([list()], [detail('none')], { settings: { consoleUrl: 'http://evil.test' } });
  await handleLink(evil.deps, QUERY);
  assert.equal(evil.fetched.length, 0, 'a non-loopback console URL was contacted');
  const forged = fake([list()], [detail('none')]);
  await handleLink(forged.deps, 'folder=%2Fsrv%2Fwork%2Fsite&harness=claudecode&session=claudecode%3A..%2F..%2Fetc');
  assert.equal(forged.terminals.length, 0);
  assert.equal(forged.fetched.length, 0, 'a forged link reached the console');
  const absent = fake([{ kind: 'list', sessions: [] }], [detail('none')]);
  await handleLink(absent.deps, QUERY);
  assert.equal(absent.terminals.length, 0);
  assert.deepEqual(absent.fetched, [STATE]);
});

test('the extension only reads: every request is a GET of the console list or of this session\'s detail', async () => {
  const f = fake([list(), list()], [detail('none'), detail('none')]);
  await handleLink(f.deps, QUERY);
  assert.ok(f.fetched.every((u) => u === STATE || u === DETAIL), f.fetched.join());
  assert.deepEqual(Object.keys(f.deps).sort(), ['choose', 'confirm', 'createTerminal', 'error', 'fetchJson', 'files', 'openExternal', 'settings', 'sleep']);
});

test('the manifest keeps untrusted workspaces unsupported and declares the two Claude settings', () => {
  const pkg = JSON.parse(readFileSync(new URL('../src/package.json', import.meta.url), 'utf8')) as Record<string, any>;
  const root = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8')) as Record<string, any>;
  for (const p of [pkg, root]) {
    if (p.capabilities === undefined) continue;
    assert.equal(p.capabilities.untrustedWorkspaces.supported, false);
    assert.equal(p.capabilities.virtualWorkspaces, false);
  }
  const props = root.contributes.configuration.properties as Record<string, { default: string }>;
  for (const k of ['cirakAttach.claudeBinary', 'cirakAttach.claudeConfigDir']) assert.ok(k in props, k);
  assert.equal(props['cirakAttach.claudeBinary'].default, '', 'there is no default binary path');
  assert.equal(props['cirakAttach.claudeConfigDir'].default, '', 'CLAUDE_CONFIG_DIR is unset unless configured');
  assert.match(root.capabilities.untrustedWorkspaces.description, /Claude/);
});
