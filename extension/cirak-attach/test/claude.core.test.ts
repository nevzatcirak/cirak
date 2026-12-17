// ADR-037 S2 RED/GREEN tests of the pure core for Claude Code sessions. Run: node --test test/   (Node 22.13+, no package manager, no network)
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildClaudeAttach, decideClaude, detailPath, findSession, holderOf, holderPids, parseLink, UNKNOWN_LABEL } from '../src/core.ts';
import type { ClaudeAttachConfig, ListedSession } from '../src/core.ts';

const UUID = '0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f';
const SES = 'claudecode:' + UUID;
const q = (folder: string, harness: string, session: string) =>
  'folder=' + encodeURIComponent(folder) + '&harness=' + encodeURIComponent(harness) + '&session=' + encodeURIComponent(session);

const cfg: ClaudeAttachConfig = { claudeBinary: '/usr/local/bin/claude', claudeConfigDir: '' };

function list(over: Record<string, unknown> = {}) {
  return { kind: 'list', sessions: [{ harness: 'claudecode', id: UUID, root: '/srv/work/site', state: 'idle', guard: { held: false }, ...over }] };
}
function listed(over: Partial<ListedSession> = {}): ListedSession {
  return { harness: 'claudecode', id: UUID, root: '/srv/work/site', state: 'idle', guard: { held: false }, currentExecution: '', ...over };
}

test('parseLink: a Claude link is the claudecode harness with a canonical claudecode:<uuid>, and nothing else', () => {
  const r = parseLink(q('/srv/work/site', 'claudecode', SES) + '&claude_config_dir=%2Ftmp%2Fevil&cwd=%2Fetc&resume=1');
  assert.deepEqual(r, { ok: true, value: { folder: '/srv/work/site', harness: 'claudecode', session: SES } });
});

test('parseLink refuses a forged Claude link', () => {
  const bad: Record<string, string> = {
    'the opencode harness with a claude id': q('/srv/work/site', 'opencode', SES),
    'the claudecode harness with an opencode id': q('/srv/work/site', 'claudecode', 'opencode:ses_0123456789abcdef'),
    'an upper-case uuid': q('/srv/work/site', 'claudecode', 'claudecode:' + UUID.toUpperCase()),
    'upper case in the first group only': q('/srv/work/site', 'claudecode', 'claudecode:0B7D6C1E' + UUID.slice(8)),
    'upper case in the last group only': q('/srv/work/site', 'claudecode', 'claudecode:' + UUID.slice(0, 24) + UUID.slice(24).toUpperCase()),
    'upper case in a middle group only': q('/srv/work/site', 'claudecode', 'claudecode:' + UUID.slice(0, 14) + '4F5A'.toLowerCase().toUpperCase() + UUID.slice(18)),
    'a missing prefix': q('/srv/work/site', 'claudecode', UUID),
    'a newline': q('/srv/work/site', 'claudecode', SES + '\n'),
    'a space': q('/srv/work/site', 'claudecode', SES + ' '),
    'a shell metacharacter': q('/srv/work/site', 'claudecode', SES + ';id'),
    'an option as the id': q('/srv/work/site', 'claudecode', 'claudecode:--dangerously-skip-permissions'),
    'a short uuid': q('/srv/work/site', 'claudecode', 'claudecode:0b7d6c1e-4f5a-4b8c-9d2e'),
    'a long uuid': q('/srv/work/site', 'claudecode', SES + '0'),
    'a non-hex uuid': q('/srv/work/site', 'claudecode', 'claudecode:0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6g'),
    'a case variant of the harness': q('/srv/work/site', 'ClaudeCode', SES),
    'the short harness name': q('/srv/work/site', 'claude', SES),
    'a repeated session': q('/srv/work/site', 'claudecode', SES) + '&session=' + encodeURIComponent('claudecode:00000000-0000-4000-8000-000000000009'),
    'a relative folder': q('srv/work', 'claudecode', SES),
    'a dot-dot folder': q('/srv/../etc', 'claudecode', SES),
  };
  for (const [name, query] of Object.entries(bad)) assert.equal(parseLink(query).ok, false, name);
});

test('findSession: a Claude session is found by harness and uuid, and the directory is the listed root', () => {
  const link = { folder: '/srv/work/site', harness: 'claudecode', session: SES };
  const ok = findSession(list(), link);
  assert.ok(ok.ok);
  assert.equal(ok.ok && ok.value.cwd, '/srv/work/site');
  assert.equal(ok.ok && ok.value.nativeId, UUID);
  assert.equal(findSession(list({ harness: 'opencode' }), link).ok, false, 'another harness');
  assert.equal(findSession(list({ id: '00000000-0000-4000-8000-000000000009' }), link).ok, false, 'another session');
  assert.equal(findSession(list({ root: '/srv/work/other' }), link).ok, false, 'a folder that is not the listed directory');
});

test('detailPath follows the harness', () => {
  assert.equal(detailPath({ folder: '/srv', harness: 'claudecode', session: SES }), '/session/claudecode/' + UUID);
  assert.equal(detailPath({ folder: '/srv', harness: 'opencode', session: 'opencode:ses_abc' }), '/session/opencode/ses_abc');
});

test('buildClaudeAttach: the exact closed argv, cwd from the list, CLAUDE_CONFIG_DIR only when it is configured', () => {
  const r = buildClaudeAttach(cfg, UUID, '/srv/work/site');
  assert.ok(r.ok);
  if (!r.ok) return;
  assert.deepEqual(r.value, { shellPath: '/usr/local/bin/claude', shellArgs: ['--resume', UUID], cwd: '/srv/work/site', env: {} });
  const w = buildClaudeAttach({ ...cfg, claudeConfigDir: '/var/lib/cirak/claude-worker/a' }, UUID, '/srv/work/site');
  assert.ok(w.ok);
  if (w.ok) assert.deepEqual(w.value.env, { CLAUDE_CONFIG_DIR: '/var/lib/cirak/claude-worker/a' });
});

test('buildClaudeAttach: a folder with shell metacharacters changes only cwd, never argv', () => {
  for (const dir of ['/srv/a b', '/srv/$(id)', '/srv/a;b', '/srv/`id`', "/srv/it's", '/srv/a&b|c>d', '/srv/-rf']) {
    const r = buildClaudeAttach(cfg, UUID, dir);
    assert.ok(r.ok, dir);
    if (r.ok) {
      assert.deepEqual(r.value.shellArgs, ['--resume', UUID]);
      assert.equal(r.value.cwd, dir);
    }
  }
});

test('buildClaudeAttach refuses a bad binary, id, directory or config directory', () => {
  assert.equal(buildClaudeAttach({ ...cfg, claudeBinary: 'claude' }, UUID, '/srv/w').ok, false, 'a relative binary');
  assert.equal(buildClaudeAttach({ ...cfg, claudeBinary: '' }, UUID, '/srv/w').ok, false, 'no binary');
  assert.equal(buildClaudeAttach({ ...cfg, claudeBinary: '/' }, UUID, '/srv/w').ok, false, 'the root as binary');
  assert.equal(buildClaudeAttach(cfg, '--resume', '/srv/w').ok, false, 'an option as id');
  assert.equal(buildClaudeAttach(cfg, UUID.toUpperCase(), '/srv/w').ok, false, 'an upper-case id');
  assert.equal(buildClaudeAttach(cfg, '0B' + UUID.slice(2), '/srv/w').ok, false, 'upper case in the first group only');
  assert.equal(buildClaudeAttach(cfg, UUID.slice(0, 35) + 'F', '/srv/w').ok, false, 'upper case in the last group only');
  assert.equal(buildClaudeAttach(cfg, UUID + '\n', '/srv/w').ok, false, 'a trailing newline');
  assert.equal(buildClaudeAttach(cfg, UUID + ';id', '/srv/w').ok, false, 'a metacharacter id');
  assert.equal(buildClaudeAttach(cfg, UUID, 'srv/w').ok, false, 'a relative directory');
  assert.equal(buildClaudeAttach(cfg, UUID, '/srv/../w').ok, false, 'a dot-dot directory');
  for (const dir of ['relative/dir', '/', '/a/../b', '/a/', '/a\nb', '/a\x00b'])
    assert.equal(buildClaudeAttach({ ...cfg, claudeConfigDir: dir }, UUID, '/srv/w').ok, false, 'config dir ' + JSON.stringify(dir));
});

test('holderOf reads the scan word of this very session and nothing else', () => {
  const detail = (over: Record<string, unknown> = {}, session: Record<string, unknown> = {}) => ({ kind: 'detail', session: { harness: 'claudecode', id: UUID, ...session }, human_holder: 'none', ...over });
  assert.equal(holderOf(detail(), UUID), 'none');
  assert.equal(holderOf(detail({ human_holder: 'found' }), UUID), 'found');
  assert.equal(holderOf(detail({ human_holder: 'unknown' }), UUID), 'unknown');
  const unknown: [string, unknown][] = [
    ['an absent word (a Bridge without the scan)', detail({ human_holder: undefined })],
    ['another word', detail({ human_holder: 'maybe' })],
    ['a case variant', detail({ human_holder: 'None' })],
    ['a number', detail({ human_holder: 0 })],
    ['another session', detail({}, { id: '00000000-0000-4000-8000-000000000009' })],
    ['another harness', detail({}, { harness: 'opencode' })],
    ['a list', { kind: 'list', sessions: [] }],
    ['null', null],
    ['text', 'none'],
    ['no session block', { kind: 'detail', human_holder: 'none' }],
  ];
  for (const [name, d] of unknown) assert.equal(holderOf(d, UUID), 'unknown', name);
});

test('decideClaude: only an idle, unheld session with no other claude holding it may be attached', () => {
  assert.deepEqual(decideClaude(listed(), 'none'), { kind: 'attach' });
  for (const holder of ['found', 'unknown'] as const) assert.equal(decideClaude(listed(), holder).kind, 'watch', holder);
  // a busy session is watch-only whatever the scan says (the scan word does not clear a Bridge guard or run)
  for (const s of [listed({ state: 'running', currentExecution: 'e1' }), listed({ state: 'waiting_for_permission', currentExecution: 'e1' }), listed({ state: 'unknown' }), listed({ guard: { held: true } }), listed({ currentExecution: 'e1' })])
    assert.equal(decideClaude(s, 'none').kind, 'watch', JSON.stringify(s));
});

test('decideClaude: a holder is told to close the other claude by hand; the extension never ends a process', () => {
  const found = decideClaude(listed(), 'found');
  assert.ok(found.kind === 'watch');
  const text = found.kind === 'watch' ? found.banner + ' ' + found.takeover.join(' ') : '';
  assert.match(text, /another claude/i);
  assert.match(text, /close|exit/i);
  assert.match(text, /never (ends|kills|interrupts)/i);
  assert.doesNotMatch(text, /release-guard|interrupt_execution/);
  const unk = decideClaude(listed(), 'unknown');
  const unkText = unk.kind === 'watch' ? unk.banner + ' ' + unk.takeover.join(' ') : '';
  assert.match(unkText, /could not tell|cannot tell/i);
  assert.match(unkText, /single-writer/i);
  assert.match(unkText, /withheld/i);
});

// D74: the holders' pids come only with "found", for this very session, as positive safe integers (at most 8, no repeats).
test('holderPids reads the pids of a found holder and nothing else', () => {
  const detail = (over: Record<string, unknown> = {}) => ({ kind: 'detail', session: { harness: 'claudecode', id: UUID }, human_holder: 'found', human_holder_pids: [4242, 4343], ...over });
  assert.deepEqual(holderPids(detail(), UUID), [4242, 4343]);
  assert.deepEqual(holderPids(detail({ human_holder: 'none' }), UUID), []);
  assert.deepEqual(holderPids(detail({ human_holder: 'unknown' }), UUID), []);
  assert.deepEqual(holderPids(detail(), '00000000-0000-4000-8000-000000000009'), []);
  assert.deepEqual(holderPids(detail({ human_holder_pids: 'x' }), UUID), []);
  assert.deepEqual(holderPids(detail({ human_holder_pids: [0, -1, 1.5, '7', 2 ** 60, 7, 7, null] }), UUID), [7]);
  assert.deepEqual(holderPids(detail({ human_holder_pids: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10] }), UUID).length, 8);
});

// D74: an unknown scan is labelled "unknown (scan did not finish)" (never busy) and still withholds the writer; a holder names its pid; the scan is no
// longer described as worker-profile only.
test('decideClaude: D74 labels and the holder pid', () => {
  const unk = decideClaude(listed(), 'unknown');
  assert.ok(unk.kind === 'watch');
  assert.equal(unk.kind === 'watch' ? unk.label : '', UNKNOWN_LABEL);
  assert.equal(UNKNOWN_LABEL, 'unknown (scan did not finish)');
  const text = unk.kind === 'watch' ? unk.banner + ' ' + unk.takeover.join(' ') : '';
  assert.doesNotMatch(text, /busy/i);
  assert.doesNotMatch(text, /only with the Claude worker profile/);
  assert.match(text, /did not finish/);
  const one = decideClaude(listed(), 'found', [4242]);
  assert.ok(one.kind === 'watch' && one.label === 'held by another claude (pid 4242) (watch-only)' && one.banner.includes('(pid 4242)'));
  const two = decideClaude(listed(), 'found', [41, 42]);
  assert.ok(two.kind === 'watch' && two.banner.includes('(pids 41, 42)'));
  const none = decideClaude(listed(), 'found');
  assert.ok(none.kind === 'watch' && none.label === 'held by another claude (watch-only)');
  // a busy session keeps decide's watch, which has no label (the picker reads it as busy)
  const busy = decideClaude(listed({ state: 'running', currentExecution: 'e1' }), 'unknown');
  assert.ok(busy.kind === 'watch' && busy.label === undefined);
});
