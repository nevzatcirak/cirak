// ATTACH-V2 (task #1201, D72 items 1 and 2): the folder session picker and the socket endpoint, with a fake VS Code. Every call is recorded.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { activate, handleFolders, handleLink } from '../src/extension.ts';
import type { Deps } from '../src/extension.ts';

const DIR = '/srv/work/proj';
const A = 'ses_0123456789abcdefAAAA';
const B = 'ses_0123456789abcdefBBBB';
const UUID = '0b1c2d3e-4f50-4617-8899-aabbccddeeff';
const SOCK = '/run/cirak/dash/dashboard.sock';

function row(over: Record<string, unknown> = {}) {
  return { harness: 'opencode', id: A, root: DIR, state: 'idle', guard: { held: false }, ...over };
}
const list = (...sessions: unknown[]) => ({ kind: 'list', sessions });

interface Opts {
  url?: string;
  socket?: string;
  choose?: (m: string, labels: string[]) => string | undefined;
  pick?: number;
  confirm?: boolean;
  detail?: (uuid: string) => unknown;
}

function fake(states: unknown[], o: Opts = {}) {
  const calls: string[] = [];
  const fetched: string[] = [];
  const terminals: { name: string; shellArgs: string[]; cwd: string }[] = [];
  let n = 0;
  const serve = (path: string) => {
    if (path.startsWith('/api/state/session/claudecode/')) return o.detail ? o.detail(path.slice(path.lastIndexOf('/') + 1)) : {};
    return states[Math.min(n++, states.length - 1)];
  };
  const deps: Deps = {
    settings: () => ({
      consoleUrl: o.url ?? '',
      consoleSocket: o.socket ?? SOCK,
      opencodeBinary: '/opt/oc/opencode',
      opencodeUrl: 'http://127.0.0.1:4196',
      opencodeUsername: '',
      opencodePasswordFile: '',
      claudeBinary: '/opt/claude/claude',
      claudeConfigDir: '',
    }),
    fetchJson: async (url) => {
      fetched.push('url ' + url);
      return serve(new URL(url).pathname);
    },
    fetchSocketJson: async (sock, path) => {
      fetched.push('socket ' + sock + ' ' + path);
      return serve(path);
    },
    files: { stat: () => ({ isFile: true, size: 3, mode: 0o100600, uid: 5 }), read: () => 'pw\n', uid: () => 5 },
    confirm: async (m) => (calls.push('confirm:' + m), o.confirm ?? true),
    choose: async (m, labels) => (calls.push('choose:' + m + ' [' + labels.join('|') + ']'), o.choose ? o.choose(m, labels) : undefined),
    pick: async (items, placeholder) => (calls.push('pick:' + placeholder + ' [' + items.map((i) => i.label + ' / ' + i.description).join('|') + ']'), o.pick),
    sleep: async () => {},
    progress: (_t, task) => task(() => {}, () => false),
    error: (m) => void calls.push('error:' + m),
    openExternal: (u) => void calls.push('open:' + u),
    createTerminal: (t) => (terminals.push(t), { show: () => void calls.push('show') }),
  };
  return { deps, calls, fetched, terminals };
}

const first = (labels: string[]) => labels[0];

test('no session in the folder: nothing is shown and no terminal opens', async () => {
  const f = fake([list(row({ root: '/srv/work/other' }))]);
  await handleFolders(f.deps, [DIR]);
  assert.deepEqual(f.calls, []);
  assert.deepEqual(f.fetched, ['socket ' + SOCK + ' /api/state'], 'one GET of the list over the dashboard socket, nothing else');
});

test('exactly one idle session: a notification offers it, and the writer opens only after the confirmation and the re-check', async () => {
  const st = list(row(), row({ id: B, state: 'running', current_execution: 'e9' }));
  const f = fake([st], { choose: (_m, labels) => first(labels) });
  await handleFolders(f.deps, [DIR]);
  assert.match(f.calls[0], /^choose:.*opencode session ses_0123456789abcdefAAAA.*\[Attach to opencode:ses_0123456789abcdefAAAA\]$/s);
  assert.ok(f.calls.some((c) => c.startsWith('confirm:')), 'the usual writer confirmation');
  assert.equal(f.terminals.length, 1);
  assert.deepEqual(f.terminals[0].shellArgs, ['attach', 'http://127.0.0.1:4196', '--session', A]);
  assert.equal(f.terminals[0].cwd, DIR);
  assert.ok(f.calls.indexOf('show') > f.calls.findIndex((c) => c.startsWith('confirm:')));
  assert.equal(f.fetched.length, 2, 'the list is read once for the offer and once more, after the confirmation, before the terminal opens');
  assert.ok(f.fetched.every((u) => u.startsWith('socket ')), 'every read goes to the socket');
});

test('a dismissed notification opens nothing', async () => {
  const f = fake([list(row())]);
  await handleFolders(f.deps, [DIR]);
  assert.equal(f.terminals.length, 0);
  assert.ok(!f.calls.some((c) => c.startsWith('confirm:')));
});

test('a declined confirmation after the notification opens nothing', async () => {
  const f = fake([list(row())], { choose: (_m, l) => first(l), confirm: false });
  await handleFolders(f.deps, [DIR]);
  assert.equal(f.terminals.length, 0);
});

test('several idle sessions: a quick pick, then the same confirmation; the busy one is not in the pick', async () => {
  const st = list(row(), row({ id: B }), row({ id: 'ses_busy', state: 'running' }));
  const f = fake([st], { pick: 1 });
  await handleFolders(f.deps, [DIR]);
  const pick = f.calls.find((c) => c.startsWith('pick:')) ?? 'no picker: ' + f.calls.join(' // ');
  assert.match(pick, /opencode:ses_0123456789abcdefAAAA/);
  assert.match(pick, /opencode:ses_0123456789abcdefBBBB/);
  assert.doesNotMatch(pick, /ses_busy/);
  assert.equal(f.terminals.length, 1);
  assert.deepEqual(f.terminals[0].shellArgs, ['attach', 'http://127.0.0.1:4196', '--session', B]);
});

test('a dismissed quick pick opens nothing', async () => {
  const f = fake([list(row(), row({ id: B }))]);
  await handleFolders(f.deps, [DIR]);
  assert.equal(f.terminals.length, 0);
  assert.ok(!f.calls.some((c) => c.startsWith('confirm:')));
});

test('a busy session only: watch-only per S3, and over the socket there is no console page to open, so only the wait is offered', async () => {
  const st = list(row({ state: 'running', current_execution: 'e9' }));
  const f = fake([st]);
  await handleFolders(f.deps, [DIR]);
  assert.equal(f.calls.length, 1);
  assert.match(f.calls[0], /^choose:This session is busy/);
  assert.match(f.calls[0], /\[Tell me when it is idle\]$/);
  assert.doesNotMatch(f.calls[0], /Open the session detail/);
  assert.match(f.calls[0], /console's own address/);
  assert.equal(f.terminals.length, 0);
  assert.ok(!f.calls.some((c) => c.startsWith('open:')));
});

test('with a loopback consoleUrl the busy banner still offers the detail page', async () => {
  const f = fake([list(row({ state: 'running' }))], { url: 'http://127.0.0.1:7788', socket: '' });
  await handleFolders(f.deps, [DIR]);
  assert.match(f.calls[0], /\[Open the session detail\|Tell me when it is idle\]$/);
  assert.deepEqual(f.fetched, ['url http://127.0.0.1:7788/api/state']);
});

test('a Claude idle session is offered only when the scan word is none; the scan is read over the same socket', async () => {
  const st = list(row({ harness: 'claudecode', id: UUID }));
  const detail = (uuid: string) => ({ kind: 'detail', session: { harness: 'claudecode', id: uuid }, human_holder: 'none' });
  const f = fake([st], { choose: (_m, l) => first(l), detail });
  await handleFolders(f.deps, [DIR]);
  assert.ok(f.fetched.includes('socket ' + SOCK + ' /api/state/session/claudecode/' + UUID));
  assert.equal(f.terminals.length, 1);
  assert.deepEqual(f.terminals[0].shellArgs, ['--resume', UUID]);

  const g = fake([st], { choose: (_m, l) => first(l), detail: (uuid) => ({ kind: 'detail', session: { harness: 'claudecode', id: uuid }, human_holder: 'found' }) });
  await handleFolders(g.deps, [DIR]);
  assert.equal(g.terminals.length, 0);
  assert.match(g.calls[0], /Another claude process/);
});

test('hostile JSON from the console: one error, nothing opened, no second request', async () => {
  for (const bad of [null, 'x', { kind: 'list', sessions: 'x' }, { kind: 'detail' }]) {
    const f = fake([bad]);
    await handleFolders(f.deps, [DIR]);
    assert.equal(f.terminals.length, 0);
    assert.equal(f.fetched.length, 1);
    assert.equal(f.calls.length, 1, JSON.stringify(bad));
    assert.match(f.calls[0], /^error:Cirak attach \(folder check\): /);
  }
});

test('a console that cannot be read: one error naming the refusal, nothing opened', async () => {
  const f = fake([]);
  f.deps.fetchSocketJson = async () => {
    const e = new Error('cirakAttach.consoleSocket: the socket must be owned by you');
    e.name = 'ConsoleRefused';
    throw e;
  };
  await handleFolders(f.deps, [DIR]);
  assert.equal(f.calls.length, 1);
  assert.match(f.calls[0], /owned by you/);
  const g = fake([]);
  g.deps.fetchSocketJson = async () => {
    throw new Error('connect ECONNREFUSED secret-ish detail');
  };
  await handleFolders(g.deps, [DIR]);
  assert.match(g.calls[0], /the console cannot be reached/);
  assert.doesNotMatch(g.calls[0], /secret-ish/, 'a transport error is not echoed');
});

test('no console configured: the folder check stays silent; both configured: one error; a bad folder list: nothing', async () => {
  const f = fake([list(row())], { url: '', socket: '' });
  await handleFolders(f.deps, [DIR]);
  assert.deepEqual(f.calls, []);
  assert.deepEqual(f.fetched, []);
  const g = fake([list(row())], { url: 'http://127.0.0.1:7788', socket: SOCK });
  await handleFolders(g.deps, [DIR]);
  assert.equal(g.calls.length, 1);
  assert.match(g.calls[0], /exactly one/);
  assert.deepEqual(g.fetched, []);
  const h = fake([list(row())]);
  await handleFolders(h.deps, ['relative', '/srv/../x', '']);
  assert.deepEqual(h.calls, []);
  assert.deepEqual(h.fetched, []);
  await handleFolders(h.deps, []);
  assert.deepEqual(h.fetched, []);
});

test('the paste-link command works over the socket too', async () => {
  const f = fake([list(row()), list(row())]);
  await handleLink(f.deps, 'folder=%2Fsrv%2Fwork%2Fproj&harness=opencode&session=' + encodeURIComponent('opencode:' + A));
  assert.equal(f.terminals.length, 1);
  assert.ok(f.fetched.every((u) => u === 'socket ' + SOCK + ' /api/state'));
});

test('the folder check never writes: only the list and the scan routes are read', async () => {
  const st = list(row(), row({ id: B }), row({ harness: 'claudecode', id: UUID }));
  const f = fake([st], { pick: 0, detail: (uuid) => ({ kind: 'detail', session: { harness: 'claudecode', id: uuid }, human_holder: 'none' }) });
  await handleFolders(f.deps, [DIR]);
  for (const u of f.fetched) assert.match(u, /^socket \S+ \/api\/state(\/session\/claudecode\/[0-9a-f-]{36})?$/);
});

// D74: in the picker an idle Claude session whose single-writer scan did not answer reads "unknown (scan did not finish)", never "busy ...: idle"; one held
// by another claude names the holder's pid; a busy session still reads busy with its state.
test('the picker describes an unknown scan as unknown, a holder by its pid, and a busy session as busy', async () => {
  const U2 = '0b1c2d3e-4f50-4617-8899-aabbccddee02';
  const U3 = '0b1c2d3e-4f50-4617-8899-aabbccddee03';
  // nothing is attachable, so the picker lists every session (the live case of #1218: every scan unknown, each row read "busy (watch-only): idle")
  const st = list(row({ harness: 'claudecode', id: UUID }), row({ harness: 'claudecode', id: U2 }), row({ harness: 'claudecode', id: U3, state: 'waiting_for_input' }), row({ id: B, state: 'running', currentExecution: 'e1' }));
  const words: Record<string, unknown> = { [UUID]: { human_holder: 'unknown' }, [U2]: { human_holder: 'found', human_holder_pids: [4242] }, [U3]: { human_holder: 'none' } };
  const f = fake([st], { detail: (uuid) => ({ kind: 'detail', session: { harness: 'claudecode', id: uuid }, ...(words[uuid] as object) }) });
  await handleFolders(f.deps, [DIR]);
  const pick = f.calls.find((c) => c.startsWith('pick:')) ?? 'no picker: ' + f.calls.join(' // ');
  assert.ok(pick.includes('claudecode:' + UUID + ' / unknown (scan did not finish)'), pick);
  assert.ok(pick.includes('claudecode:' + U2 + ' / held by another claude (pid 4242) (watch-only)'), pick);
  assert.ok(pick.includes('claudecode:' + U3 + ' / busy (watch-only): waiting_for_input'), pick);
  assert.ok(pick.includes('opencode:' + B + ' / busy (watch-only): running'), pick);
  assert.ok(!/busy \(watch-only\): idle/.test(pick), 'an idle session reads busy: ' + pick);
});

// ---- activation over a fake vscode module ----

function fakeVSCode(trusted: boolean, folders: { scheme: string; fsPath: string }[]) {
  const log: string[] = [];
  let grant: (() => void) | undefined;
  const vscode = {
    window: {
      registerUriHandler: () => ({ dispose() {} }),
      showWarningMessage: async () => undefined,
      showInformationMessage: async (m: string) => (log.push('info:' + m), undefined),
      showErrorMessage: async (m: string) => log.push('error:' + m),
      showInputBox: async () => undefined,
      showQuickPick: async () => undefined,
      createTerminal: () => ({ show() {} }),
      withProgress: async (_o: unknown, t: (p: unknown, k: unknown) => Promise<unknown>) => t({ report() {} }, { isCancellationRequested: false }),
    },
    ProgressLocation: { Notification: 15 },
    workspace: {
      isTrusted: trusted,
      workspaceFolders: folders.map((u) => ({ uri: u })),
      onDidGrantWorkspaceTrust: (fn: () => void) => ((grant = fn), { dispose() {} }),
      getConfiguration: () => ({ get: (k: string, d: string) => (k === 'consoleSocket' ? SOCK : d) }),
    },
    env: { openExternal: async () => true },
    commands: { registerCommand: () => ({ dispose() {} }) },
    Uri: { parse: (s: string) => s },
  };
  return { vscode, log, grant: () => grant?.() };
}

test('activation in a trusted folder reads the list once over the socket; an untrusted one waits for the trust grant', async () => {
  const fetched: string[] = [];
  const sock = async (_s: string, p: string) => (fetched.push(p), list(row({ state: 'running' })));
  const url = async () => {
    throw new Error('no URL is configured');
  };
  const t = fakeVSCode(true, [{ scheme: 'file', fsPath: DIR }, { scheme: 'vscode-remote', fsPath: '/elsewhere' }]);
  await activate({ subscriptions: [] }, t.vscode as never, { stat: () => ({ isFile: true, size: 1, mode: 0o600, uid: 1 }), read: () => '', uid: () => 1 }, url, sock);
  assert.deepEqual(fetched, ['/api/state']);
  assert.match(t.log.join('\n'), /This session is busy/);

  fetched.length = 0;
  const u = fakeVSCode(false, [{ scheme: 'file', fsPath: DIR }]);
  await activate({ subscriptions: [] }, u.vscode as never, { stat: () => ({ isFile: true, size: 1, mode: 0o600, uid: 1 }), read: () => '', uid: () => 1 }, url, sock);
  assert.deepEqual(fetched, [], 'nothing is read in an untrusted workspace');
  u.vscode.workspace.isTrusted = true;
  u.grant();
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(fetched, ['/api/state']);
});

test('the manifest activates on start-up only in a trusted workspace and declares the socket setting', async () => {
  const { readFileSync } = await import('node:fs');
  const pkg = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8'));
  assert.ok(pkg.activationEvents.includes('onStartupFinished'));
  assert.equal(pkg.capabilities.untrustedWorkspaces.supported, false, 'never activated in Restricted Mode');
  assert.equal(pkg.contributes.configuration.properties['cirakAttach.consoleSocket'].default, '');
  assert.equal(pkg.contributes.configuration.properties['cirakAttach.consoleUrl'].default, '');
  assert.ok(!pkg.activationEvents.includes('*'), 'no eager activation');
});
