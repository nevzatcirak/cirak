// ADR-037 S1 RED/GREEN tests of the pure core. Run: node --test test/   (Node 22.13+, no package manager, no network)
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildOpenCodeAttach, decide, detailPath, findSession, parseLink, readPasswordFile, normalizeLoopbackUrl } from '../src/core.ts';
import type { AttachConfig, ListedSession } from '../src/core.ts';

const SES = 'opencode:ses_0123456789abcdefABCDEF';
const NATIVE = 'ses_0123456789abcdefABCDEF';
const q = (folder: string, harness: string, session: string) =>
  'folder=' + encodeURIComponent(folder) + '&harness=' + encodeURIComponent(harness) + '&session=' + encodeURIComponent(session);

const cfg: AttachConfig = { opencodeBinary: '/opt/opencode/bin/opencode', opencodeUrl: 'http://127.0.0.1:4196', username: '' };

function list(over: Record<string, unknown> = {}, extra: unknown[] = []) {
  return {
    kind: 'list',
    sessions: [{ harness: 'opencode', id: NATIVE, root: '/srv/work/proj', state: 'idle', guard: { held: false }, ...over }, ...extra],
  };
}

test('parseLink: the happy path and the unknown parameters it ignores', () => {
  const r = parseLink(q('/srv/work/proj', 'opencode', SES) + '&evil=1&command=rm');
  assert.deepEqual(r, { ok: true, value: { folder: '/srv/work/proj', harness: 'opencode', session: SES } });
});

test('parseLink refuses a forged or malformed link', () => {
  const bad: Record<string, string> = {
    'a wrong-shape id': q('/srv/work/proj', 'opencode', 'ses_0123456789'),
    'a shell metacharacter in the id': q('/srv/work/proj', 'opencode', 'opencode:ses_abc;rm -rf /'),
    'a substitution': q('/srv/work/proj', 'opencode', 'opencode:ses_$(id)'),
    'a space': q('/srv/work/proj', 'opencode', 'opencode:ses_a b'),
    'a newline': q('/srv/work/proj', 'opencode', 'opencode:ses_abc\n'),
    'an unbounded id': q('/srv/work/proj', 'opencode', 'opencode:ses_' + 'a'.repeat(200)),
    'a claude id': q('/srv/work/proj', 'opencode', 'claudecode:0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f'),
    'the claude harness (S2)': q('/srv/work/proj', 'claudecode', SES),
    'an upper-case harness': q('/srv/work/proj', 'OpenCode', SES),
    'a relative folder': q('srv/work', 'opencode', SES),
    'a dot-dot folder': q('/srv/../etc', 'opencode', SES),
    'a trailing slash': q('/srv/work/', 'opencode', SES),
    'a control character in the folder': q('/srv/w\x01rk', 'opencode', SES),
    'a repeated key': q('/srv/work/proj', 'opencode', SES) + '&session=' + encodeURIComponent('opencode:ses_other'),
    'a missing key': 'folder=%2Fsrv&harness=opencode',
    'a malformed escape': 'folder=%E0%A4%A&harness=opencode&session=x',
    'an oversize query': 'x=' + 'a'.repeat(5000),
  };
  for (const [name, query] of Object.entries(bad)) assert.equal(parseLink(query).ok, false, name);
});

test('findSession: the id must be in the console list, with the same harness, and the folder is the listed directory', () => {
  const link = { folder: '/srv/work/proj', harness: 'opencode', session: SES };
  const ok = findSession(list(), link);
  assert.ok(ok.ok);
  assert.equal(ok.ok && ok.value.cwd, '/srv/work/proj');
  assert.equal(ok.ok && ok.value.nativeId, NATIVE);

  assert.equal(findSession(list({ id: 'ses_other' }), link).ok, false, 'an id that is not listed');
  assert.equal(findSession({ kind: 'list', sessions: [] }, link).ok, false, 'an empty list');
  assert.equal(findSession(list({ harness: 'claudecode' }), link).ok, false, 'another harness');
  assert.equal(findSession(list({ root: '/srv/work/other' }), link).ok, false, 'a folder that is not the listed directory');
  assert.equal(findSession(list({ root: '/srv/work/proj/' }), link).ok, false, 'a listed directory that is not clean');
  assert.equal(findSession({ ...list(), truncated: true, sessions: [] }, link).ok, false, 'a truncated list');
  for (const junk of [null, 7, 'x', {}, { kind: 'detail' }, { kind: 'list', sessions: 'x' }]) assert.equal(findSession(junk, link).ok, false);
});

test('findSession reads the working directory from the list, never from the link', () => {
  // the folder of the link must be byte-equal to the listed root; a look-alike is refused, so cwd can only be the listed value
  const link = { folder: '/srv/work/proj', harness: 'opencode', session: SES };
  const r = findSession(list({ root: '/srv/work/proj' }), link);
  assert.ok(r.ok);
  const forged = { folder: '/srv/work/proj/../../etc', harness: 'opencode', session: SES };
  assert.equal(findSession(list(), forged).ok, false);
});

function listed(over: Partial<ListedSession>): ListedSession {
  return { harness: 'opencode', id: NATIVE, root: '/srv/work/proj', state: 'idle', guard: { held: false }, currentExecution: '', ...over };
}

test('decide: only an idle, unheld session with no execution may be attached', () => {
  assert.deepEqual(decide(listed({})), { kind: 'attach' });
  for (const s of [
    listed({ state: 'running', currentExecution: 'exec1' }),
    listed({ state: 'waiting_for_permission', currentExecution: 'exec1' }),
    listed({ state: 'unknown' }),
    listed({ state: 'idle', guard: { held: true } }),
    listed({ state: 'idle', currentExecution: 'exec1' }),
    listed({ state: 'something-new' }),
  ]) assert.equal(decide(s).kind, 'watch', JSON.stringify(s));
});

test('decide: a running run is told to interrupt from Chat, an unknown one only to release by hand', () => {
  const run = decide(listed({ state: 'running', currentExecution: 'exec1' }));
  assert.ok(run.kind === 'watch');
  const runText = run.kind === 'watch' ? run.takeover.join(' ') : '';
  assert.match(runText, /interrupt_execution/);
  assert.doesNotMatch(runText, /release-guard/);
  const unk = decide(listed({ state: 'unknown' }));
  const unkText = unk.kind === 'watch' ? unk.takeover.join(' ') : '';
  assert.match(unkText, /cirak admin release-guard/);
  assert.match(unkText, /--ticket/);
  assert.doesNotMatch(unkText, /interrupt_execution/);
});

test('buildOpenCodeAttach: the exact closed argv, cwd from the list, the password in the environment only', () => {
  const r = buildOpenCodeAttach(cfg, NATIVE, '/srv/work/proj', 'S3CR3T-sentinel');
  assert.ok(r.ok);
  if (!r.ok) return;
  assert.deepEqual(r.value.shellArgs, ['attach', 'http://127.0.0.1:4196', '--session', NATIVE]);
  assert.equal(r.value.shellPath, '/opt/opencode/bin/opencode');
  assert.equal(r.value.cwd, '/srv/work/proj');
  assert.deepEqual(r.value.env, { OPENCODE_SERVER_PASSWORD: 'S3CR3T-sentinel' });
  assert.ok(!JSON.stringify([r.value.shellPath, r.value.shellArgs, r.value.cwd]).includes('S3CR3T'), 'the password reached argv');
  const named = buildOpenCodeAttach({ ...cfg, username: 'ops' }, NATIVE, '/srv/work/proj', '');
  assert.ok(named.ok && named.value.env.OPENCODE_SERVER_USERNAME === 'ops' && !('OPENCODE_SERVER_PASSWORD' in named.value.env));
});

test('buildOpenCodeAttach: a folder with shell metacharacters changes only cwd, never argv', () => {
  for (const dir of ['/srv/a b', '/srv/$(id)', '/srv/a;b', '/srv/`id`', "/srv/it's", '/srv/a&b|c>d']) {
    const r = buildOpenCodeAttach(cfg, NATIVE, dir, '');
    assert.ok(r.ok, dir);
    if (r.ok) {
      assert.deepEqual(r.value.shellArgs, ['attach', 'http://127.0.0.1:4196', '--session', NATIVE]);
      assert.equal(r.value.cwd, dir);
    }
  }
});

test('buildOpenCodeAttach: the server URL is the configured one, never a literal; non-loopback and malformed values are refused', () => {
  const r = buildOpenCodeAttach({ ...cfg, opencodeUrl: 'http://localhost:5999' }, NATIVE, '/srv/w', '');
  assert.ok(r.ok && r.value.shellArgs[1] === 'http://localhost:5999');
  for (const bad of ['', 'http://example.com:4096', 'http://127.0.0.1.evil.test', 'http://user:pw@127.0.0.1:4096', 'http://127.0.0.1:4096/x', 'http://127.0.0.1:4096?a=1', 'ftp://127.0.0.1', 'http://127.0.0.1 :4096', 'file:///etc/passwd'])
    assert.equal(buildOpenCodeAttach({ ...cfg, opencodeUrl: bad }, NATIVE, '/srv/w', '').ok, false, bad);
  assert.equal(normalizeLoopbackUrl('http://[::1]:4096').ok, true);
});

test('buildOpenCodeAttach refuses a bad binary, id, directory or username', () => {
  assert.equal(buildOpenCodeAttach({ ...cfg, opencodeBinary: 'opencode' }, NATIVE, '/srv/w', '').ok, false, 'a relative binary');
  assert.equal(buildOpenCodeAttach({ ...cfg, opencodeBinary: '' }, NATIVE, '/srv/w', '').ok, false, 'no binary');
  assert.equal(buildOpenCodeAttach(cfg, 'ses_a;b', '/srv/w', '').ok, false, 'a bad id');
  assert.equal(buildOpenCodeAttach(cfg, '--session', '/srv/w', '').ok, false, 'an option as id');
  assert.equal(buildOpenCodeAttach(cfg, NATIVE, 'srv/w', '').ok, false, 'a relative directory');
  assert.equal(buildOpenCodeAttach({ ...cfg, username: 'a b' }, NATIVE, '/srv/w', '').ok, false, 'a bad username');
});

const okFs = (over: Partial<{ isFile: boolean; size: number; mode: number; uid: number }> = {}, text = 'hunter2\n') => ({
  stat: () => ({ isFile: true, size: text.length, mode: 0o100600, uid: 1000, ...over }),
  read: () => text,
  uid: () => 1000,
});

test('readPasswordFile: a private small regular file of this user; the content never appears in a refusal', () => {
  assert.deepEqual(readPasswordFile(okFs(), '/etc/cirak/oc-password'), { ok: true, value: 'hunter2' });
  for (const [name, fs] of Object.entries({
    'group readable': okFs({ mode: 0o100640 }),
    'world readable': okFs({ mode: 0o100644 }),
    'another owner': okFs({ uid: 0 }),
    'not a file': okFs({ isFile: false }),
    'too big': okFs({ size: 5000 }),
    'empty': okFs({ size: 0 }),
    'two lines': okFs({}, 'a\nb\n'),
  })) {
    const r = readPasswordFile(fs, '/etc/cirak/oc-password');
    assert.equal(r.ok, false, name);
    assert.ok(!JSON.stringify(r).includes('hunter2'), name + ' leaked the content');
  }
  assert.equal(readPasswordFile(okFs(), 'relative').ok, false);
  assert.equal(readPasswordFile({ ...okFs(), stat: () => { throw new Error('boom hunter2'); } }, '/x/y').ok, false);
});

test('detailPath is built from the validated session only', () => {
  assert.equal(detailPath({ folder: '/srv', harness: 'opencode', session: SES }), '/session/opencode/' + NATIVE);
});
