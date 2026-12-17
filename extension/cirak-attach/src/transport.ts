// ATTACH-V2 (task #1201, D72 item 2): the console reads of the extension, GET only and bounded. Over the dashboard's Unix socket the socket and its directory
// are checked before every connection (checkConsoleSocket: this user, 0600 in 0700, no link); over a loopback URL nothing follows a redirect. Only a closed set
// of console paths can be requested, a body larger than the bound or a slow answer fails, and a status other than 200 fails.
import * as http from 'node:http';
import * as fs from 'node:fs';
import { checkConsoleSocket } from './core.ts';
import type { DirStat, SocketStat } from './core.ts';

export const MAX_BODY = 4 * 1024 * 1024;
export const TIMEOUT_MS = 5000;

export interface Limits {
  maxBytes: number;
  timeoutMs: number;
}

export interface SocketFs {
  lstat(path: string): SocketStat & DirStat;
  uid(): number;
}

export const realSocketFs: SocketFs = {
  lstat: (p) => {
    const s = fs.lstatSync(p);
    return { isSocket: s.isSocket(), isSymlink: s.isSymbolicLink(), isDirectory: s.isDirectory(), mode: s.mode, uid: s.uid };
  },
  uid: () => (typeof process.getuid === 'function' ? process.getuid() : -1),
};

// refused is the error of a check the extension made itself: its message is safe to show (a key name and a rule, never a value of the console).
function refused(message: string): Error {
  const e = new Error(message);
  e.name = 'ConsoleRefused';
  return e;
}

const PATH_RE = /^\/api\/state(\/session\/claudecode\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?$/;

// consolePath admits the two routes the extension reads: the list and a Claude session's detail (the single-writer scan word).
export function consolePath(p: string): boolean {
  return typeof p === 'string' && PATH_RE.test(p);
}

function dirOf(p: string): string {
  const i = p.lastIndexOf('/');
  return i <= 0 ? '/' : p.slice(0, i);
}

export function checkSocket(fsx: SocketFs, path: string): void {
  let sock: SocketStat;
  let dir: DirStat;
  try {
    dir = fsx.lstat(dirOf(path));
  } catch {
    throw refused('cirakAttach.consoleSocket: the socket directory cannot be read');
  }
  try {
    sock = fsx.lstat(path);
  } catch {
    throw refused('cirakAttach.consoleSocket: there is no socket at that path (is the Bridge running with dashboard.socket?)');
  }
  const ok = checkConsoleSocket(sock, dir, fsx.uid());
  if (!ok.ok) throw refused(ok.reason);
}

// getJsonOverSocket makes one GET of a console path over the dashboard socket and parses the JSON answer.
export function getJsonOverSocket(fsx: SocketFs, socketPath: string, urlPath: string, limits: Limits = { maxBytes: MAX_BODY, timeoutMs: TIMEOUT_MS }): Promise<unknown> {
  try {
    if (!consolePath(urlPath)) throw refused('the extension reads only the console list and a session detail');
    checkSocket(fsx, socketPath);
  } catch (e) {
    return Promise.reject(e);
  }
  return new Promise((resolve, reject) => {
    let done = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let req: http.ClientRequest | undefined;
    const finish = (err: Error | null, value?: unknown) => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      if (err) {
        req?.destroy();
        reject(err);
      } else resolve(value);
    };
    req = http.request({ socketPath, path: urlPath, method: 'GET', headers: { host: 'localhost', accept: 'application/json' }, agent: false }, (res) => {
      if (res.statusCode !== 200) {
        res.resume();
        return finish(new Error('the console answered status ' + res.statusCode));
      }
      const chunks: Buffer[] = [];
      let n = 0;
      res.on('data', (c: Buffer) => {
        n += c.length;
        if (n > limits.maxBytes) return finish(new Error('the console answer is larger than ' + limits.maxBytes + ' bytes'));
        chunks.push(c);
      });
      res.on('end', () => {
        if (done) return;
        let v: unknown;
        try {
          v = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        } catch {
          return finish(new Error('the console answer is not JSON'));
        }
        finish(null, v);
      });
      res.on('error', (e: Error) => finish(e));
    });
    timer = setTimeout(() => finish(new Error('the console did not answer within ' + limits.timeoutMs + ' ms')), limits.timeoutMs);
    req.on('error', (e: Error) => finish(e));
    req.end();
  });
}

// getJsonOverUrl makes one GET of a console path at a loopback origin (already normalized by consoleEndpoint): no redirect, the same bound and timeout.
export async function getJsonOverUrl(url: string, limits: Limits = { maxBytes: MAX_BODY, timeoutMs: TIMEOUT_MS }): Promise<unknown> {
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    throw refused('the console URL does not parse');
  }
  if (!consolePath(u.pathname) || u.search !== '' || u.hash !== '') throw refused('the extension reads only the console list and a session detail');
  const res = await fetch(url, { method: 'GET', redirect: 'error', signal: AbortSignal.timeout(limits.timeoutMs) });
  if (res.status !== 200) throw new Error('the console answered status ' + res.status);
  const reader = res.body?.getReader();
  if (!reader) throw new Error('the console answered no body');
  const chunks: Uint8Array[] = [];
  let n = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    n += value.length;
    if (n > limits.maxBytes) {
      await reader.cancel();
      throw new Error('the console answer is larger than ' + limits.maxBytes + ' bytes');
    }
    chunks.push(value);
  }
  return JSON.parse(Buffer.concat(chunks).toString('utf8'));
}
