// ADR-037 slices S1 and S2: the pure core of the "Cirak attach" extension. No VS Code import, no I/O of its own (the glue injects every read), so every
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
// S2: the canonical Claude Code session id, the form claudecode.ParseSessionID accepts (lower-case, 8-4-4-4-12, nothing else).
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const CLAUDE_SESSION_RE = /^claudecode:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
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
  if (harness === 'opencode') {
    if (!SESSION_RE.test(session)) return fail('the session id is not an OpenCode session id');
  } else if (harness === 'claudecode') {
    if (!CLAUDE_SESSION_RE.test(session)) return fail('the session id is not a Claude Code session id (claudecode:<lower-case uuid>)');
  } else {
    return fail('only OpenCode and Claude Code sessions can be attached (harness=opencode or harness=claudecode)');
  }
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
  nativeId: string; // the part after the harness prefix: ses_... for OpenCode, the uuid for Claude Code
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
  // wait (D71 DQ-B): whether waiting can make the session attachable. False for the two decisions that can never resolve by themselves: a state the
  // extension reads as unknown (only the operator's release-guard changes it) and an unknown single-writer scan (the scan is off or unavailable).
  // label (D74): the picker's description of a watch-only Claude session that the single-writer scan withholds; a decision without one is described as busy.
  | { kind: 'watch'; banner: string; takeover: string[]; wait: boolean; label?: string };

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
        wait: true,
        banner: 'This session is busy: Cirak is running a prompt in it' + run + '. A writer attach is withheld.',
        takeover: [
          'To take over, interrupt the run from Chat with the interrupt_execution tool' + run + ', then open this link again.',
          'The extension never interrupts a run itself.',
        ],
      };
    case 'waiting_for_permission':
      return {
        kind: 'watch',
        wait: true,
        banner: 'This session is busy: a permission request is waiting' + run + '. A writer attach is withheld.',
        takeover: [
          'Answer or reject the permission from Chat (reply_permission), or interrupt the run (interrupt_execution)' + run + ', then open this link again.',
          'The extension never answers a permission or interrupts a run itself.',
        ],
      };
    case 'waiting_for_input':
      // D70 (#1124): a Claude session whose transcript ends with a question nobody has answered. Not an attach: the claude that asked it still holds the session.
      return {
        kind: 'watch',
        wait: true,
        banner: 'This session is waiting for an answer: it asked a question and nobody has answered it (the console detail page shows it). A writer attach is withheld.',
        takeover: [
          'Answer the question in the terminal where that claude runs (or close that claude), then open this link again.',
          'The extension never answers a question, never ends a process and never releases a guard; Cirak never answers it either.',
        ],
      };
    case 'idle':
      return {
        kind: 'watch',
        wait: true,
        banner: 'This session reads idle, but a Bridge guard or execution still holds it' + run + '. A writer attach is withheld.',
        takeover: ['Wait until the run ends, then open this link again.'],
      };
    default:
      return {
        kind: 'watch',
        wait: false, // D71 DQ-B: nothing but the operator's release-guard ends this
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
  return '/session/' + link.harness + '/' + link.session.slice(link.harness.length + 1);
}

// ---- ADR-037 S2: Claude Code ---------------------------------------------------------------------------------------------------------------

export type Holder = 'none' | 'found' | 'unknown';

// holderOf reads the single-writer scan word of the Bridge (ADR-035 section 4 S3) from the session detail JSON (GET /api/state/session/claudecode/<uuid>):
// "none" only when this very session's detail says so, in one of the three words. Anything else (an absent word from a Bridge without the scan, another
// word, another session, another harness, junk) is "unknown", and unknown withholds the writer attach.
export function holderOf(detail: unknown, uuid: string): Holder {
  if (typeof detail !== 'object' || detail === null) return 'unknown';
  const d = detail as { kind?: unknown; session?: unknown; human_holder?: unknown };
  if (d.kind !== 'detail' || typeof d.session !== 'object' || d.session === null) return 'unknown';
  const s = d.session as { harness?: unknown; id?: unknown };
  if (s.harness !== 'claudecode' || s.id !== uuid) return 'unknown';
  return d.human_holder === 'none' || d.human_holder === 'found' ? d.human_holder : 'unknown';
}

// MAX_HOLDER_PIDS bounds the pids the extension shows (the Bridge sends at most 8).
const MAX_HOLDER_PIDS = 8;

// holderPids reads the holders' pids (D74) of this very session's detail, only when its word is "found": positive safe integers, at most MAX_HOLDER_PIDS,
// in the order given. Anything else is no pid (the banner then names none).
export function holderPids(detail: unknown, uuid: string): number[] {
  if (holderOf(detail, uuid) !== 'found') return [];
  const raw = (detail as { human_holder_pids?: unknown }).human_holder_pids;
  if (!Array.isArray(raw)) return [];
  const out: number[] = [];
  for (const p of raw) {
    if (typeof p === 'number' && Number.isSafeInteger(p) && p > 0 && !out.includes(p)) out.push(p);
    if (out.length === MAX_HOLDER_PIDS) break;
  }
  return out;
}

// UNKNOWN_LABEL is the picker's description of a session whose single-writer scan did not answer (D74): never "busy", which an idle session is not.
export const UNKNOWN_LABEL = 'unknown (scan did not finish)';

// decideClaude is the single-writer check for a Claude session (ADR-037 section 4, section 4a, Q6): the checks of decide (an idle session that holds no Bridge
// guard and has no execution) AND the scan word "none". A holder or an unknown scan is watch-only with a banner and instructions for the operator; the
// extension never ends a process and never releases a guard.
export function decideClaude(s: ListedSession, holder: Holder, pids: number[] = []): Decision {
  const base = decide(s);
  if (base.kind === 'watch') return base;
  if (holder === 'none') return base;
  if (holder === 'found') {
    const who = pids.length === 0 ? '' : pids.length === 1 ? ' (pid ' + pids[0] + ')' : ' (pids ' + pids.join(', ') + ')';
    return {
      kind: 'watch',
      wait: true, // the other claude may exit
      label: 'held by another claude' + who + ' (watch-only)',
      banner: 'Another claude process of your user' + who + ' holds this session (a terminal, tmux or another editor). A writer attach is withheld: two writers on one transcript lose messages.',
      takeover: ['To take over, close the other claude (exit it in its own terminal) and open this link again.', 'The extension never ends, kills or interrupts another process.'],
    };
  }
  return {
    kind: 'watch',
    wait: false, // D71 DQ-B: an off or unavailable scan does not come back by waiting
    label: UNKNOWN_LABEL,
    banner: 'Cirak could not tell whether another claude holds this session: the single-writer process scan did not finish (or is not available on this Bridge). A writer attach is withheld.',
    takeover: [
      'The Bridge scans its own user\'s processes for a claude that resumes this session (D74); the console detail page shows the same verdict. Open this link again to retry the scan.',
      'If you have confirmed that no other claude has this session open, resume it yourself in a terminal. The extension will not do it without the scan.',
    ],
  };
}

export interface ClaudeAttachConfig {
  claudeBinary: string; // absolute path of the claude client
  claudeConfigDir: string; // CLAUDE_CONFIG_DIR of the worker profile (ADR-035 Q7 a), "" when none is configured
}

export function validateClaudeConfig(c: ClaudeAttachConfig): Parsed<true> {
  const bin = c.claudeBinary ?? '';
  if (typeof bin !== 'string' || !bin.startsWith('/') || !cleanFolder(bin) || bin === '/') return fail('cirakAttach.claudeBinary must be the absolute path of the claude client');
  const dir = c.claudeConfigDir ?? '';
  if (dir !== '' && (typeof dir !== 'string' || !cleanFolder(dir) || dir === '/')) return fail('cirakAttach.claudeConfigDir must be an absolute clean path (or empty)');
  return { ok: true, value: true };
}

// buildClaudeAttach is the closed template of the Claude attach (ADR-037 S2, C1 and C3): `claude --resume <uuid>` with cwd = the listed session directory.
// The argv is a closed array (the uuid has passed UUID_RE, never an option), the directory comes from the console list, and CLAUDE_CONFIG_DIR is set only
// when a worker profile is configured in the settings: never from the link, never from the session list. No secret is involved.
export function buildClaudeAttach(cfg: ClaudeAttachConfig, uuid: string, cwd: string): Parsed<Command> {
  const v = validateClaudeConfig(cfg);
  if (!v.ok) return v;
  if (!UUID_RE.test(uuid)) return fail('the session id is not a Claude Code session uuid');
  if (!cleanFolder(cwd)) return fail('the session directory is not an absolute clean path');
  const env: Record<string, string> = {};
  if ((cfg.claudeConfigDir ?? '') !== '') env.CLAUDE_CONFIG_DIR = cfg.claudeConfigDir;
  return { ok: true, value: { shellPath: cfg.claudeBinary, shellArgs: ['--resume', uuid], cwd, env } };
}

// ---- ATTACH-V2 (task #1201, D72 items 1 and 2): the console endpoint and the folder session picker -----------------------------------------------

// Endpoint is where the console list is read: a loopback URL (dashboard.addr) or the dashboard's own Unix socket (dashboard.socket, D72 item 2). The
// dashboard serves one of the two and never both, so exactly one of the settings may be set.
export type Endpoint = { kind: 'url'; base: string } | { kind: 'socket'; path: string };

export function consoleEndpoint(consoleUrl: string, consoleSocket: string): Parsed<Endpoint> {
  const url = typeof consoleUrl === 'string' ? consoleUrl : '';
  const sock = typeof consoleSocket === 'string' ? consoleSocket : '';
  if (url !== '' && sock !== '') return fail('set exactly one of cirakAttach.consoleUrl and cirakAttach.consoleSocket (the dashboard serves dashboard.addr or dashboard.socket, never both)');
  if (sock !== '') {
    if (!cleanFolder(sock) || sock === '/') return fail('cirakAttach.consoleSocket must be the absolute clean path of the dashboard socket (dashboard.socket)');
    return { ok: true, value: { kind: 'socket', path: sock } };
  }
  if (url === '') return fail('no console is configured: set cirakAttach.consoleSocket (dashboard.socket) or cirakAttach.consoleUrl (a loopback dashboard.addr)');
  const u = normalizeLoopbackUrl(url);
  if (!u.ok) return fail('cirakAttach.consoleUrl: ' + u.reason);
  return { ok: true, value: { kind: 'url', base: u.value } };
}

export interface SocketStat {
  isSocket: boolean;
  isSymlink: boolean;
  mode: number;
  uid: number;
}
export interface DirStat {
  isDirectory: boolean;
  isSymlink: boolean;
  mode: number;
  uid: number;
}

// checkConsoleSocket is the rule the Bridge applies to its own sockets (internal/dashboard/listen_linux.go): the parent directory is this user's and exactly
// 0700, the socket is a socket (not a link) of this user and exactly 0600 (srw-------). Both stats are lstat, so a link at either place is refused.
export function checkConsoleSocket(sock: SocketStat, dir: DirStat, uid: number): Parsed<true> {
  if (typeof uid !== 'number' || uid < 0) return fail('cirakAttach.consoleSocket: this process has no user id to compare the socket owner with');
  if (dir.isSymlink || !dir.isDirectory) return fail('cirakAttach.consoleSocket: the socket directory must be a directory, not a link');
  if (dir.uid !== uid || (dir.mode & 0o7777) !== 0o700) return fail('cirakAttach.consoleSocket: the socket directory must be owned by you with mode 0700, as the dashboard makes it');
  if (sock.isSymlink || !sock.isSocket) return fail('cirakAttach.consoleSocket: the path is not a socket (a link is refused)');
  if (sock.uid !== uid) return fail('cirakAttach.consoleSocket: the socket must be owned by you (code-server must run as the Bridge\'s user)');
  if ((sock.mode & 0o7777) !== 0o600) return fail('cirakAttach.consoleSocket: the socket must have mode srw------- (0600), as the dashboard makes it');
  return { ok: true, value: true };
}

export interface FolderCandidate {
  link: Link; // built from the listed row only: folder = the row's directory, session = harness:id
  session: ListedSession;
}

const MAX_LISTED = 20000;
const OC_ID_RE = /^ses_[A-Za-z0-9]{1,128}$/;

function own(r: Record<string, unknown>, k: string): unknown {
  return Object.prototype.hasOwnProperty.call(r, k) ? r[k] : undefined;
}

// sessionsInFolder reads the console list strictly (D72 item 1): an answer that is not a list is refused; a row is a candidate only when its own fields name
// a supported harness, an id of that harness's shape and a directory byte-equal to the folder, and it is not archived. Anything else is skipped, never
// guessed. A missing guard reads as held and a missing state as unknown, so a short row can only be watch-only.
export function sessionsInFolder(state: unknown, folder: string): Parsed<{ candidates: FolderCandidate[]; truncated: boolean }> {
  if (!cleanFolder(folder)) return fail('the folder is not an absolute clean path');
  if (typeof state !== 'object' || state === null || Array.isArray(state)) return fail('the console answered no session list');
  const s = state as Record<string, unknown>;
  const rows = own(s, 'sessions');
  if (own(s, 'kind') !== 'list' || !Array.isArray(rows)) return fail('the console answered no session list');
  if (rows.length > MAX_LISTED) return fail('the console list is longer than the extension reads');
  const t = own(s, 'truncated');
  const truncated = t === true || (typeof t === 'string' && t !== '');
  const candidates: FolderCandidate[] = [];
  for (const raw of rows as unknown[]) {
    if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) continue;
    const r = raw as Record<string, unknown>;
    const harness = own(r, 'harness');
    const id = own(r, 'id');
    const root = own(r, 'root');
    if (typeof harness !== 'string' || typeof id !== 'string' || typeof root !== 'string') continue;
    if (root !== folder || own(r, 'archived') === true) continue;
    if (harness === 'opencode') {
      if (!OC_ID_RE.test(id)) continue;
    } else if (harness === 'claudecode') {
      if (!UUID_RE.test(id)) continue;
    } else continue;
    const g = own(r, 'guard');
    const guard = (typeof g === 'object' && g !== null ? g : {}) as Record<string, unknown>;
    const held = own(guard, 'held');
    const gs = own(guard, 'state');
    const st = own(r, 'state');
    const cur = own(r, 'current_execution');
    candidates.push({
      link: { folder: root, harness, session: harness + ':' + id },
      session: {
        harness,
        id,
        root,
        state: typeof st === 'string' ? st : 'unknown',
        guard: { held: held === true || held === undefined, state: typeof gs === 'string' ? gs : undefined },
        currentExecution: typeof cur === 'string' ? cur : '',
      },
    });
  }
  return { ok: true, value: { candidates, truncated } };
}

export type FolderPlan =
  | { kind: 'none' }
  | { kind: 'offer'; c: FolderCandidate } // exactly one attachable: a notification offers it (D72 item 1)
  | { kind: 'pick'; list: FolderCandidate[] } // several attachable, or several busy and none attachable: a quick pick
  | { kind: 'watch'; c: FolderCandidate }; // one busy and none attachable: watch-only (S3)

// planFolder decides what the folder open shows. Only an attachable session is ever offered for a writer, and even then the usual confirmation and re-check
// run before a terminal opens (the plan offers, it never attaches).
export function planFolder(items: { c: FolderCandidate; decision: Decision }[]): FolderPlan {
  const attachable = items.filter((i) => i.decision.kind === 'attach').map((i) => i.c);
  if (attachable.length === 1) return { kind: 'offer', c: attachable[0] };
  if (attachable.length > 1) return { kind: 'pick', list: attachable };
  if (items.length === 0) return { kind: 'none' };
  if (items.length === 1) return { kind: 'watch', c: items[0].c };
  return { kind: 'pick', list: items.map((i) => i.c) };
}
