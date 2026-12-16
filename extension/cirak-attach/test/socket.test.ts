// ATTACH-V2 (task #1201, D72 item 2): the bounded GET over the dashboard's Unix socket, against a real fake socket server in a temporary 0700 directory.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as http from 'node:http';
import { chmodSync, lstatSync, mkdtempSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { getJsonOverSocket, realSocketFs } from '../src/transport.ts';
import { handleFolders } from '../src/extension.ts';
import type { Deps } from '../src/extension.ts';

const DIR = '/srv/work/proj';
const A = 'ses_0123456789abcdefAAAA';
const B = 'ses_0123456789abcdefBBBB';
const row = (over: Record<string, unknown> = {}) => ({ harness: 'opencode', id: A, root: DIR, state: 'idle', guard: { held: false }, ...over });

interface Seen {
  method: string;
  url: string;
  body: number;
}

async function server(answer: (req: http.IncomingMessage, res: http.ServerResponse) => void) {
  const dir = mkdtempSync(join(tmpdir(), 'cirak-attach-'));
  chmodSync(dir, 0o700);
  const path = join(dir, 'dashboard.sock');
  const seen: Seen[] = [];
  const srv = http.createServer((req, res) => {
    let body = 0;
    req.on('data', (c: Buffer) => (body += c.length));
    req.on('end', () => {
      seen.push({ method: req.method ?? '', url: req.url ?? '', body });
      answer(req, res);
    });
  });
  await new Promise<void>((r) => srv.listen(path, () => r()));
  chmodSync(path, 0o600);
  const close = async () => {
    srv.closeAllConnections();
    await new Promise<void>((r) => srv.close(() => r()));
    rmSync(dir, { recursive: true, force: true });
  };
  return { dir, path, seen, close };
}

const json = (v: unknown) => (_req: http.IncomingMessage, res: http.ServerResponse) => {
  res.writeHead(200, { 'content-type': 'application/json' });
  res.end(JSON.stringify(v));
};

test('the socket GET reads the list once, GET only, no body, the given path only', async () => {
  const s = await server(json({ kind: 'list', sessions: [row()] }));
  try {
    const got = await getJsonOverSocket(realSocketFs, s.path, '/api/state');
    assert.deepEqual(got, { kind: 'list', sessions: [row()] });
    assert.deepEqual(s.seen, [{ method: 'GET', url: '/api/state', body: 0 }]);
  } finally {
    await s.close();
  }
});

test('a socket that is not 0600, sits in a directory that is not 0700, is a link or belongs to another user is refused before any connection', async () => {
  const s = await server(json({ kind: 'list', sessions: [] }));
  try {
    chmodSync(s.path, 0o660);
    await assert.rejects(getJsonOverSocket(realSocketFs, s.path, '/api/state'), (e: Error) => e.name === 'ConsoleRefused' && /consoleSocket/.test(e.message));
    chmodSync(s.path, 0o600);
    chmodSync(s.dir, 0o750);
    await assert.rejects(getJsonOverSocket(realSocketFs, s.path, '/api/state'), (e: Error) => e.name === 'ConsoleRefused');
    chmodSync(s.dir, 0o700);
    const link = join(s.dir, 'link.sock');
    symlinkSync(s.path, link);
    await assert.rejects(getJsonOverSocket(realSocketFs, link, '/api/state'), (e: Error) => e.name === 'ConsoleRefused');
    // wrong owner: the same socket seen by a process of another uid
    const other = { ...realSocketFs, uid: () => lstatSync(s.path).uid + 1 };
    await assert.rejects(getJsonOverSocket(other, s.path, '/api/state'), (e: Error) => e.name === 'ConsoleRefused' && /owned by you/.test(e.message));
    await assert.rejects(getJsonOverSocket(realSocketFs, join(s.dir, 'absent.sock'), '/api/state'), (e: Error) => e.name === 'ConsoleRefused');
    assert.deepEqual(s.seen, [], 'no request reached the server');
  } finally {
    await s.close();
  }
});

test('hostile answers fail: bad JSON, a status other than 200, an oversize body, a server that never answers', async () => {
  const bad = await server((_q, res) => (res.writeHead(200), res.end('{"kind":"list",')));
  try {
    await assert.rejects(getJsonOverSocket(realSocketFs, bad.path, '/api/state'));
  } finally {
    await bad.close();
  }
  const status = await server((_q, res) => (res.writeHead(503), res.end('{}')));
  try {
    await assert.rejects(getJsonOverSocket(realSocketFs, status.path, '/api/state'), /status 503/);
  } finally {
    await status.close();
  }
  const big = await server((_q, res) => {
    res.writeHead(200);
    res.end(JSON.stringify({ kind: 'list', sessions: [], pad: 'x'.repeat(5000) }));
  });
  try {
    await assert.rejects(getJsonOverSocket(realSocketFs, big.path, '/api/state', { maxBytes: 1024, timeoutMs: 2000 }), /larger than/);
  } finally {
    await big.close();
  }
  const mute = await server(() => {});
  // a guard closes the mute server if the client's own timeout ever stops working, so a regression fails the assertion instead of hanging the run
  const guard = setTimeout(() => void mute.close(), 3000);
  try {
    await assert.rejects(getJsonOverSocket(realSocketFs, mute.path, '/api/state', { maxBytes: 1024, timeoutMs: 200 }), /did not answer/);
  } finally {
    clearTimeout(guard);
    await mute.close();
  }
});

test('only a closed set of console paths is ever requested', async () => {
  const s = await server(json({}));
  try {
    for (const p of ['api/state', '/api/state?x=1', '/api/admin', '/api/state/session/claudecode/../../x', 'http://evil/', '/api/state#f']) {
      await assert.rejects(getJsonOverSocket(realSocketFs, s.path, p), (e: Error) => e.name === 'ConsoleRefused', p);
    }
    assert.deepEqual(s.seen, []);
  } finally {
    await s.close();
  }
});

// end to end: the fake socket server, the real transport, the folder picker over a fake UI
function ui(path: string, calls: string[], pick?: number) {
  const terminals: { shellArgs: string[] }[] = [];
  const deps: Deps = {
    settings: () => ({ consoleUrl: '', consoleSocket: path, opencodeBinary: '/opt/oc/opencode', opencodeUrl: 'http://127.0.0.1:4196', opencodeUsername: '', opencodePasswordFile: '', claudeBinary: '', claudeConfigDir: '' }),
    fetchJson: async () => {
      throw new Error('no URL');
    },
    fetchSocketJson: (sock, p) => getJsonOverSocket(realSocketFs, sock, p),
    files: { stat: () => ({ isFile: true, size: 1, mode: 0o600, uid: 1 }), read: () => '', uid: () => 1 },
    confirm: async (m) => (calls.push('confirm:' + m), true),
    choose: async (m, labels) => (calls.push('choose:' + m), labels.find((l) => l.startsWith('Attach to '))),
    pick: async (items) => (calls.push('pick:' + items.length), pick),
    sleep: async () => {},
    progress: (_t, task) => task(() => {}, () => false),
    error: (m) => void calls.push('error:' + m),
    openExternal: (u) => void calls.push('open:' + u),
    createTerminal: (t) => (terminals.push(t), { show: () => void calls.push('show') }),
  };
  return { deps, terminals };
}

test('end to end over a real socket: idle, busy, none, several, hostile JSON, oversize-safe, wrong mode', async () => {
  const cases: [string, unknown, (calls: string[], terms: { shellArgs: string[] }[]) => void, number?][] = [
    ['idle', { kind: 'list', sessions: [row()] }, (c, t) => (assert.equal(t.length, 1), assert.ok(c.some((x) => x.startsWith('confirm:'))))],
    ['busy', { kind: 'list', sessions: [row({ state: 'running' })] }, (c, t) => (assert.equal(t.length, 0), assert.match(c[0], /busy/))],
    ['none', { kind: 'list', sessions: [row({ root: '/elsewhere' })] }, (c, t) => (assert.deepEqual(c, []), assert.equal(t.length, 0))],
    ['several', { kind: 'list', sessions: [row(), row({ id: B })] }, (c, t) => (assert.ok(c.includes('pick:2')), assert.equal(t.length, 1)), 0],
    ['hostile', { kind: 'list', sessions: 'drop table' }, (c, t) => (assert.equal(t.length, 0), assert.match(c[0], /^error:/))],
  ];
  for (const [name, state, check, pick] of cases) {
    const s = await server(json(state));
    try {
      const calls: string[] = [];
      const u = ui(s.path, calls, pick);
      await handleFolders(u.deps, [DIR]);
      check(calls, u.terminals);
      assert.ok(s.seen.every((r) => r.method === 'GET' && r.body === 0 && r.url === '/api/state'), name);
    } finally {
      await s.close();
    }
  }
  const s = await server(json({ kind: 'list', sessions: [row()] }));
  try {
    chmodSync(s.path, 0o666);
    const calls: string[] = [];
    const u = ui(s.path, calls);
    await handleFolders(u.deps, [DIR]);
    assert.equal(u.terminals.length, 0);
    assert.match(calls[0], /^error:.*consoleSocket/);
    assert.deepEqual(s.seen, []);
  } finally {
    await s.close();
  }
});
