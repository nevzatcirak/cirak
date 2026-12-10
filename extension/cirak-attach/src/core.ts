// ADR-037 slice S1: the pure core of the "Cirak attach" extension. No VS Code import, no I/O of its own (the glue injects every read), so every
// rule below is a plain function a test can call. The extension never trusts the link: it parses it strictly, finds the session in the console's
// own list, takes the working directory from that list (never from the link), builds the attach argv as a closed array and carries the
// password through the environment only.

export interface Link {
  folder: string;
  harness: string;
  session: string;
}

export type Parsed<T> = { ok: true; value: T } | { ok: false; reason: string };

const SESSION_RE = /^opencode:ses_[A-Za-z0-9]{1,128}$/;
const MAX_QUERY = 2048;

function fail<T>(reason: string): Parsed<T> {
  return { ok: false, reason };
}

// cleanFolder: absolute, clean (no `.`/`..`/empty element, no trailing slash), no control character. The same rule as the Go builder.
export function cleanFolder(p: string): boolean {
  if (typeof p !== 'string' || p.length < 1 || p.length > 4096 || p[0] !== '/') return false;
  for (let i = 0; i < p.length; i++) {
    const c = p.charCodeAt(i);
    if (c < 0x20 || c === 0x7f) return false;
  }
  if (p === '/') return true;
  if (p.endsWith('/')) return false;
  for (const el of p.slice(1).split('/')) {
    if (el === '' || el === '.' || el === '..') return false;
  }
  return true;
}

// parseLink reads the query of the deep link (no leading `?`). Only folder, harness and session are read; everything else is ignored. A key that
// appears twice, a missing key, a bad percent escape, or a value out of its shape refuses the link.
export function parseLink(query: string): Parsed<Link> {
  if (typeof query !== 'string' || query.length > MAX_QUERY) return fail('the link is not a short query string');
  const got: Record<string, string> = {};
  for (const pair of query.replace(/^\?/, '').split('&')) {
    const i = pair.indexOf('=');
    if (i < 1) continue;
    let key: string;
    let val: string;
    try {
      key = decodeURIComponent(pair.slice(0, i));
      val = decodeURIComponent(pair.slice(i + 1));
    } catch {
      return fail('the link has a malformed percent escape');
    }
    if (key !== 'folder' && key !== 'harness' && key !== 'session') continue;
    if (Object.prototype.hasOwnProperty.call(got, key)) return fail('the link repeats ' + key);
    got[key] = val;
  }
  const { folder, harness, session } = got;
  if (folder === undefined || harness === undefined || session === undefined) return fail('the link needs folder, harness and session');
  if (!cleanFolder(folder)) return fail('the folder is not an absolute clean path');
  if (harness !== 'opencode') return fail('only OpenCode sessions can be attached (harness=opencode)');
  if (!SESSION_RE.test(session)) return fail('the session id is not an OpenCode session id');
  return { ok: true, value: { folder, harness, session } };
}

export interface ListedSession {
  harness: string;
  id: string;
  root: string;
  state: string;
  guard: { held: boolean; state?: string };
  currentExecution: string;
}

export interface Found {
  session: ListedSession;
  nativeId: string; // ses_... (the part after opencode:)
  cwd: string; // the session's own directory, from the console list
}

// findSession looks the link up in the console's own list (GET /api/state). The id must be listed with the same harness, the folder must be the
// listed session's root byte for byte (so it is one of the admitted roots the console shows), and the working directory is taken from the list.
export function findSession(state: unknown, link: Link): Parsed<Found> {
  if (typeof state !== 'object' || state === null) return fail('the console answered no session list');
  const s = state as { kind?: unknown; sessions?: unknown; truncated?: unknown };
  if (s.kind !== 'list' || !Array.isArray(s.sessions)) return fail('the console answered no session list');
  for (const raw of s.sessions as unknown[]) {
    if (typeof raw !== 'object' || raw === null) continue;
    const r = raw as Record<string, unknown>;
    if (typeof r.harness !== 'string' || typeof r.id !== 'string' || typeof r.root !== 'string') continue;
    if (r.harness !== link.harness || r.harness + ':' + r.id !== link.session) continue;
    if (r.root !== link.folder) return fail('the folder of the link is not the session\'s directory in the console list');
    if (!cleanFolder(r.root)) return fail('the console lists an unusable directory for this session');
    const guard = (typeof r.guard === 'object' && r.guard !== null ? r.guard : {}) as { held?: unknown; state?: unknown };
    const listed: ListedSession = {
      harness: r.harness,
      id: r.id,
      root: r.root,
      state: typeof r.state === 'string' ? r.state : 'unknown',
      guard: { held: guard.held === true || guard.held === undefined, state: typeof guard.state === 'string' ? guard.state : undefined },
      currentExecution: typeof r.current_execution === 'string' ? r.current_execution : '',
    };
    return { ok: true, value: { session: listed, nativeId: r.id, cwd: r.root } };
  }
  if (s.truncated === true) return fail('the console list is truncated and does not show this session');
  return fail('the session is not in the console list');
}

export type Decision =
  | { kind: 'attach' }
  | { kind: 'watch'; banner: string; takeover: string[] };

// decide is the single-writer check (ADR-037 section 4, Q2, Q3). Only a session that reads idle, holds no Bridge guard and has no current
// execution may be attached. Anything else is watch-only with a banner and the take-over instructions: the instructions are text for the operator,
// and nothing here (or anywhere in the extension) interrupts a run or releases a guard.
export function decide(s: ListedSession): Decision {
  if (s.state === 'idle' && !s.guard.held && s.currentExecution === '') return { kind: 'attach' };
  const run = s.currentExecution !== '' ? ' (execution ' + s.currentExecution + ')' : '';
  switch (s.state) {
    case 'running':
      return {
        kind: 'watch',
        banner: 'This session is busy: Cirak is running a prompt in it' + run + '. A writer attach is withheld.',
        takeover: [
          'To take over, interrupt the run from Chat with the interrupt_execution tool' + run + ', then open this link again.',
          'The extension never interrupts a run itself.',
        ],
      };
    case 'waiting_for_permission':
      return {
        kind: 'watch',
        banner: 'This session is busy: a permission request is waiting' + run + '. A writer attach is withheld.',
        takeover: [
          'Answer or reject the permission from Chat (reply_permission), or interrupt the run (interrupt_execution)' + run + ', then open this link again.',
          'The extension never answers a permission or interrupts a run itself.',
        ],
      };
    case 'idle':
      return {
        kind: 'watch',
        banner: 'This session reads idle, but a Bridge guard or execution still holds it' + run + '. A writer attach is withheld.',
        takeover: ['Wait until the run ends, then open this link again.'],
      };
    default:
      return {
        kind: 'watch',
        banner: 'This session\'s state is unknown (an earlier run did not end cleanly)' + run + '. A writer attach is withheld.',
        takeover: [
          'Only you can release it: run `cirak admin release-guard <session> --ticket <ticket>` yourself, with the evidence step of ADR-020.',
          'There is no interrupt for an unknown session, and the extension never releases a guard.',
        ],
      };
  }
}

export interface AttachConfig {
  opencodeBinary: string; // absolute path of the opencode client
  opencodeUrl: string; // harness.opencode.url, loopback only
  username: string; // harness.opencode.username, optional
}

const LOOPBACK = new Set(['127.0.0.1', 'localhost', '[::1]']);

// normalizeLoopbackUrl: http(s) to a loopback host, no userinfo, no path beyond `/`, no query or fragment. Returns the origin.
export function normalizeLoopbackUrl(raw: string): Parsed<string> {
  if (typeof raw !== 'string' || raw.length === 0 || raw.length > 256) return fail('no URL is configured');
  for (let i = 0; i < raw.length; i++) {
    const c = raw.charCodeAt(i);
    if (c <= 0x20 || c >= 0x7f) return fail('the URL has a space or control character');
  }
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return fail('the URL does not parse');
  }
  if ((u.protocol !== 'http:' && u.protocol !== 'https:') || u.username !== '' || u.password !== '' || u.search !== '' || u.hash !== '' || (u.pathname !== '/' && u.pathname !== '')) {
    return fail('the URL must be http(s)://<loopback host>[:port] only');
  }
  if (!LOOPBACK.has(u.hostname)) return fail('the URL must name a loopback host (127.0.0.1, localhost or [::1])');
  return { ok: true, value: u.origin };
}

export function validateConfig(c: AttachConfig): Parsed<{ url: string }> {
  if (typeof c.opencodeBinary !== 'string' || !c.opencodeBinary.startsWith('/') || !cleanFolder(c.opencodeBinary) || c.opencodeBinary === '/') {
    return fail('cirakAttach.opencodeBinary must be the absolute path of the opencode client');
  }
  const u = normalizeLoopbackUrl(c.opencodeUrl);
  if (!u.ok) return fail('cirakAttach.opencodeUrl (the harness.opencode.url): ' + u.reason);
  if (c.username !== '' && !/^[A-Za-z0-9._-]{1,64}$/.test(c.username)) return fail('cirakAttach.opencodeUsername has an unusual shape');
  return { ok: true, value: { url: u.value } };
}

export interface Command {
  shellPath: string;
  shellArgs: string[];
  cwd: string;
  env: Record<string, string>;
}

// buildOpenCodeAttach is the closed template of the OpenCode attach: the pinned 1.19.x client is `opencode attach <url> --session <id>` (the
// documented per-session flag; `opencode mini` does not exist as a command at 1.19.6, see the ADR's "As built" note). The argv is a closed array:
// the id has passed SESSION_RE, the URL is the configured loopback URL, and the cwd is the listed session directory. The password travels in
// OPENCODE_SERVER_PASSWORD only, never in argv, and is not part of the returned argv or name.
export function buildOpenCodeAttach(cfg: AttachConfig, nativeId: string, cwd: string, password: string): Parsed<Command> {
  const v = validateConfig(cfg);
  if (!v.ok) return v;
  if (!/^ses_[A-Za-z0-9]{1,128}$/.test(nativeId)) return fail('the session id is not an OpenCode session id');
  if (!cleanFolder(cwd)) return fail('the session directory is not an absolute clean path');
  const env: Record<string, string> = {};
  if (password !== '') env.OPENCODE_SERVER_PASSWORD = password;
  if (cfg.username !== '') env.OPENCODE_SERVER_USERNAME = cfg.username;
  return { ok: true, value: { shellPath: cfg.opencodeBinary, shellArgs: ['attach', v.value.url, '--session', nativeId], cwd, env } };
}

export interface FileApi {
  stat(path: string): { isFile: boolean; size: number; mode: number; uid: number };
  read(path: string): string;
  uid(): number;
}

// readPasswordFile reads harness.opencode.password_file: absolute, a regular file of at most 4 KiB, owned by this user, not readable by group or
// others (the secret-file rule of the Bridge). The trailing newline is dropped. A failure never includes the content.
export function readPasswordFile(fs: FileApi, path: string): Parsed<string> {
  if (typeof path !== 'string' || !cleanFolder(path) || path === '/') return fail('cirakAttach.opencodePasswordFile must be an absolute path');
  let st;
  try {
    st = fs.stat(path);
  } catch {
    return fail('the password file cannot be read');
  }
  if (!st.isFile || st.size < 1 || st.size > 4096) return fail('the password file is not a small regular file');
  if ((st.mode & 0o077) !== 0) return fail('the password file must not be readable by group or others (chmod 600)');
  if (st.uid !== fs.uid()) return fail('the password file is not owned by this user');
  let text: string;
  try {
    text = fs.read(path);
  } catch {
    return fail('the password file cannot be read');
  }
  const pw = text.replace(/\r?\n$/, '');
  if (pw === '' || /[\r\n\0]/.test(pw)) return fail('the password file does not hold one line');
  return { ok: true, value: pw };
}

// detailPath is the console page of the session, for the watch-only view (the console detail, no native client).
export function detailPath(link: Link): string {
  return '/session/opencode/' + link.session.slice('opencode:'.length);
}
