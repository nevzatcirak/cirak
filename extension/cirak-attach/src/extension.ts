// ADR-037 slices S1 and S2, and ATTACH-V2 (task #1201, D72 items 1 and 2): the VS Code glue of the "Cirak attach" extension. Everything it does goes through the injected Deps, so a test drives it with a
// fake and records every call. The rules (what may be attached, what the argv is) live in core.ts.
//
// What this file never does: it never runs a shell (no sendText, no child process), never calls an interrupt or a release (the console is read with
// GET only), and never opens a writer terminal without the in-extension confirmation. The folder session picker (D72 item 1) only offers: an offered
// session goes through the same confirmation and re-check as a pasted link.

import {
  buildClaudeAttach,
  buildOpenCodeAttach,
  cleanFolder,
  consoleEndpoint,
  decide,
  decideClaude,
  detailPath,
  findSession,
  holderOf,
  holderPids,
  parseLink,
  planFolder,
  readPasswordFile,
  sessionsInFolder,
  validateClaudeConfig,
} from './core.ts';
import type { AttachConfig, Decision, Endpoint, FileApi, FolderCandidate, Found, Holder, Link, ListedSession } from './core.ts';

export interface Settings {
  consoleUrl: string; // the console, loopback only (dashboard.addr); exactly one of consoleUrl and consoleSocket
  consoleSocket: string; // ATTACH-V2 (D72 item 2): the dashboard's Unix socket (dashboard.socket), this user's, 0600 in a 0700 directory
  opencodeBinary: string;
  opencodeUrl: string; // harness.opencode.url
  opencodeUsername: string;
  opencodePasswordFile: string; // harness.opencode.password_file
  claudeBinary: string; // S2: the claude client, absolute
  claudeConfigDir: string; // S2: CLAUDE_CONFIG_DIR of the worker profile, "" when none
}

export interface TerminalOptions {
  name: string;
  shellPath: string;
  shellArgs: string[];
  cwd: string;
  env: Record<string, string>;
}

export interface Deps {
  settings(): Settings;
  // fetchJson makes one GET and parses the JSON; it never sends a body or a method other than GET.
  fetchJson(url: string): Promise<unknown>;
  // fetchSocketJson makes one GET of a console path over the dashboard socket (D72 item 2), after checking the socket; GET only, bounded.
  fetchSocketJson(socketPath: string, path: string): Promise<unknown>;
  files: FileApi;
  // confirm shows the in-extension confirmation and resolves true only on the explicit "attach as writer" choice.
  confirm(message: string): Promise<boolean>;
  // choose shows a banner with the take-over instructions and the labels the operator may pick (ADR-037 S3: open the console detail, or be told when the session is idle);
  // it resolves the picked label, or undefined when the banner was dismissed.
  choose(message: string, labels: string[]): Promise<string | undefined>;
  // pick shows a quick pick of sessions (D72 item 1) and resolves the index picked, or undefined when it was dismissed.
  pick(items: { label: string; description: string }[], placeholder: string): Promise<number | undefined>;
  // sleep is the pause between two polls of a wait.
  sleep(ms: number): Promise<void>;
  // progress (D71 DQ-C) runs a wait under a progress indicator the operator can cancel: report shows a message, cancelled() turns true once the operator cancels.
  progress<T>(title: string, task: (report: (message: string) => void, cancelled: () => boolean) => Promise<T>): Promise<T>;
  error(message: string): void;
  openExternal(url: string): void;
  createTerminal(options: TerminalOptions): { show(): void };
}

// ADR-037 S3: how the extension waits for a busy session. Only GET reads of the console, one every POLL_MS, at most MAX_POLLS of them (5 minutes); nothing is interrupted, released or answered.
export const POLL_MS = 5000;
export const MAX_POLLS = 60;
const LABEL_DETAIL = 'Open the session detail';
const LABEL_WAIT = 'Tell me when it is idle';
const SOCKET_DETAIL = 'The extension reads the console through the dashboard socket and knows no address of the console to open: open the session in the console at the console\'s own address.';

// get reads one console path (the list or a session detail) at the configured endpoint.
function get(deps: Deps, ep: Endpoint, path: string): Promise<unknown> {
  return ep.kind === 'url' ? deps.fetchJson(ep.base + path) : deps.fetchSocketJson(ep.path, path);
}

// unreachable is the reason shown for a failed read: a refusal the extension made itself is named (a key and a rule), any other error is not echoed.
function unreachable(e: unknown): string {
  return e instanceof Error && e.name === 'ConsoleRefused' ? e.message : 'the console cannot be reached';
}

// labels are what a watch-only banner offers: the console detail page only when the console has a loopback address to open.
function labels(ep: Endpoint, wait: boolean): string[] {
  const out = ep.kind === 'url' ? [LABEL_DETAIL] : [];
  if (wait) out.push(LABEL_WAIT);
  return out;
}

function openDetail(deps: Deps, ep: Endpoint, link: Link): void {
  if (ep.kind === 'url') deps.openExternal(ep.base + detailPath(link));
}

interface Assessment {
  found: Found;
  decision: Decision;
}
type Assessed = { ok: true; value: Assessment } | { ok: false; reason: string; cancelled?: boolean };

// assess is the single-writer check of one moment: the console list (and, for a Claude session that reads idle, the scan word of its detail), decided by core.ts.
async function assess(deps: Deps, ep: Endpoint, link: Link): Promise<Assessed> {
  const got = await lookup(deps, ep, link);
  if (!got.ok) return got;
  const decision = link.harness === 'claudecode' ? await decideFor(deps, ep, got.value.session, got.value.nativeId) : decide(got.value.session);
  return { ok: true, value: { found: got.value, decision } };
}

// waitUntilIdle polls the console, GET only, until the session decides "attach", the console cannot be read, the decision can no longer resolve by waiting
// (D71 DQ-B), the operator cancels (D71 DQ-C) or the bound is reached. It never offers anything itself: the caller shows the writer confirmation, and re-checks
// once more before the terminal opens. A cancel is seen before each pause and after it, so no request is made once the operator has cancelled (at most one
// pause of POLL_MS passes before the wait notices).
async function waitUntilIdle(deps: Deps, ep: Endpoint, link: Link): Promise<Assessed> {
  return deps.progress('Cirak attach: waiting for ' + link.harness + ' session ' + link.session + ' to be idle', async (report, cancelled) => {
    const stopped: Assessed = { ok: false, reason: 'the wait was cancelled', cancelled: true };
    for (let i = 0; i < MAX_POLLS; i++) {
      if (cancelled()) return stopped;
      await deps.sleep(POLL_MS);
      if (cancelled()) return stopped;
      const left = Math.ceil(((MAX_POLLS - i) * POLL_MS) / 60000);
      report('check ' + (i + 1) + ' of ' + MAX_POLLS + ': about ' + left + (left === 1 ? ' minute' : ' minutes') + ' left; Cancel stops the wait and opens nothing');
      const a = await assess(deps, ep, link);
      if (!a.ok) return { ok: false, reason: a.reason + ' (the wait ended)' };
      const d = a.value.decision;
      if (d.kind === 'attach') return a;
      if (!d.wait) return { ok: false, reason: 'the session cannot become attachable by waiting: ' + d.banner + ' (the wait ended)' };
    }
    return { ok: false, reason: 'the session is still busy after ' + (MAX_POLLS * POLL_MS) / 60000 + ' minutes' };
  });
}

function watchText(d: Decision & { kind: 'watch' }, ep: Endpoint): string {
  return d.banner + '\n' + d.takeover.join('\n') + (ep.kind === 'socket' ? '\n' + SOCKET_DETAIL : '');
}

// handleLink is the whole flow for one deep link query: the strict link, the console list, the decision; a busy session is watch-only (the console detail, or a bounded wait);
// an idle one needs the in-extension confirmation and a re-check before the terminal opens.
export async function handleLink(deps: Deps, query: string): Promise<void> {
  const parsed = parseLink(query);
  if (!parsed.ok) return deps.error('Cirak attach refused the link: ' + parsed.reason);
  const settings = deps.settings();
  const ep = consoleEndpoint(settings.consoleUrl ?? '', settings.consoleSocket ?? '');
  if (!ep.ok) return deps.error('Cirak attach: ' + ep.reason + ' (nothing was opened)');
  return attachFlow(deps, ep.value, parsed.value);
}

// attachFlow is the single-writer flow of one session, whether it came from a pasted link or from the folder picker: the console list, the decision, the
// watch-only banner or the confirmation, the re-check, the terminal. The folder picker passes the assessment it has just made from the same list (pre), so
// the list is not read twice before the banner or the confirmation; the re-check after the confirmation always reads it again.
async function attachFlow(deps: Deps, ep: Endpoint, link: Link, pre?: Assessment): Promise<void> {
  const settings = deps.settings();
  const claude = link.harness === 'claudecode';

  // The console list: the one source of truth (fail closed when it cannot be read).
  let first: Assessed = pre !== undefined ? { ok: true, value: pre } : await assess(deps, ep, link);
  if (!first.ok) return deps.error('Cirak attach: ' + first.reason + ' (no attach and no view was opened)');
  if (first.value.decision.kind === 'watch') {
    // D71 DQ-B: the wait is offered only when waiting can make the session attachable.
    const d = first.value.decision;
    const choice = await deps.choose(watchText(d, ep), labels(ep, d.wait));
    if (choice === LABEL_DETAIL) openDetail(deps, ep, link);
    if (choice !== LABEL_WAIT || !d.wait) return;
    const idle = await waitUntilIdle(deps, ep, link);
    if (!idle.ok) {
      if (idle.cancelled) return; // the operator cancelled: nothing to report
      return deps.error('Cirak attach: ' + idle.reason + ' (nothing was opened)');
    }
    first = idle; // the writer attach is offered again only now, and through the same confirmation and re-check as for an idle session
  }

  const cfg = { claudeBinary: settings.claudeBinary ?? '', claudeConfigDir: settings.claudeConfigDir ?? '' };
  if (claude) {
    const valid = validateClaudeConfig(cfg);
    if (!valid.ok) return deps.error('Cirak attach: ' + valid.reason + ' (nothing was opened)');
  }
  // A bare link never opens a writer by itself; the operator confirms first.
  const sure = await deps.confirm(
    claude
      ? 'Attach to claudecode session ' + first.value.found.nativeId + ' as a writer? No other claude may use it at the same time, and Cirak must not run a prompt in it.'
      : 'Attach to opencode session ' + link.session + ' as a writer? Cirak and you must not write to it at the same time.',
  );
  if (!sure) return;

  // The check is re-run once before the terminal opens, and the directory is re-checked against the list.
  const again = await assess(deps, ep, link);
  if (!again.ok) return deps.error('Cirak attach: ' + again.reason + ' (no attach and no view was opened)');
  if (again.value.found.cwd !== first.value.found.cwd) return deps.error('Cirak attach: the session directory changed in the console list (nothing was opened)');
  if (again.value.decision.kind === 'watch') {
    if ((await deps.choose(watchText(again.value.decision, ep), labels(ep, false))) === LABEL_DETAIL) openDetail(deps, ep, link);
    return;
  }

  if (claude) {
    const cmd = buildClaudeAttach(cfg, again.value.found.nativeId, again.value.found.cwd);
    if (!cmd.ok) return deps.error('Cirak attach: ' + cmd.reason + ' (nothing was opened)');
    deps.createTerminal({ name: 'Claude ' + again.value.found.nativeId, ...cmd.value }).show();
    return;
  }
  const ocfg: AttachConfig = { opencodeBinary: settings.opencodeBinary, opencodeUrl: settings.opencodeUrl, username: settings.opencodeUsername };
  let password = '';
  if (settings.opencodePasswordFile !== '') {
    const pw = readPasswordFile(deps.files, settings.opencodePasswordFile);
    if (!pw.ok) return deps.error('Cirak attach: ' + pw.reason + ' (nothing was opened)');
    password = pw.value;
  }
  const cmd = buildOpenCodeAttach(ocfg, again.value.found.nativeId, again.value.found.cwd, password);
  if (!cmd.ok) return deps.error('Cirak attach: ' + cmd.reason + ' (nothing was opened)');
  deps.createTerminal({ name: 'OpenCode ' + again.value.found.nativeId, ...cmd.value }).show();
}

// holderLookup reads the Bridge's single-writer scan word of one Claude session, with the holders' pids when it is "found" (D74): GET of that session's
// detail, nothing else. A console that cannot be read or answers anything but the three words is "unknown".
async function holderLookup(deps: Deps, ep: Endpoint, uuid: string): Promise<{ holder: Holder; pids: number[] }> {
  try {
    const detail = await get(deps, ep, '/api/state/session/claudecode/' + uuid);
    return { holder: holderOf(detail, uuid), pids: holderPids(detail, uuid) };
  } catch {
    return { holder: 'unknown', pids: [] };
  }
}

// decideFor is decideClaude over a fresh scan word, asked only for a session that reads idle and unheld (a busy one is watch-only whatever the scan says, so
// the scan is not run for it).
async function decideFor(deps: Deps, ep: Endpoint, s: ListedSession, uuid: string): Promise<Decision> {
  if (decide(s).kind === 'watch') return decide(s);
  const h = await holderLookup(deps, ep, uuid);
  return decideClaude(s, h.holder, h.pids);
}

async function lookup(deps: Deps, ep: Endpoint, link: Link) {
  let state: unknown;
  try {
    state = await get(deps, ep, '/api/state');
  } catch (e) {
    return { ok: false as const, reason: unreachable(e) };
  }
  return findSession(state, link);
}

// ---- ATTACH-V2 (task #1201, D72 item 1): the session picker of a trusted folder -------------------------------------------------------------------

const LABEL_ATTACH = 'Attach to ';

function sessionLabel(c: FolderCandidate): string {
  return c.link.session;
}

// pickDescription is the picker's second line of a candidate: idle when it may be attached, the single-writer label when the scan withholds it (D74: an
// unknown scan reads "unknown (scan did not finish)", never busy), and busy with the listed state otherwise.
export function pickDescription(c: FolderCandidate, d: Decision | undefined): string {
  if (d?.kind === 'attach') return 'idle';
  if (d?.kind === 'watch' && d.label !== undefined) return d.label;
  return 'busy (watch-only): ' + c.session.state;
}

// handleFolders runs once when the extension activates in a trusted workspace: it reads the console list (one GET), keeps the sessions whose listed directory
// is one of the open folders byte for byte, and then: exactly one attachable session is offered in a notification; several are offered in a quick pick; a
// busy one only is watch-only (S3); none shows nothing. Whatever is chosen goes through attachFlow, so the confirmation and the re-check run as for a link.
// With no console configured it stays silent (the extension may be installed before it is set up).
export async function handleFolders(deps: Deps, folders: string[]): Promise<void> {
  const roots = [...new Set(folders.filter((f) => typeof f === 'string' && cleanFolder(f)))];
  if (roots.length === 0) return;
  const settings = deps.settings();
  if ((settings.consoleUrl ?? '') === '' && (settings.consoleSocket ?? '') === '') return;
  const ep = consoleEndpoint(settings.consoleUrl ?? '', settings.consoleSocket ?? '');
  if (!ep.ok) return deps.error('Cirak attach (folder check): ' + ep.reason);
  let state: unknown;
  try {
    state = await get(deps, ep.value, '/api/state');
  } catch (e) {
    return deps.error('Cirak attach (folder check): ' + unreachable(e));
  }
  const candidates: FolderCandidate[] = [];
  for (const root of roots) {
    const got = sessionsInFolder(state, root);
    if (!got.ok) return deps.error('Cirak attach (folder check): ' + got.reason);
    candidates.push(...got.value.candidates);
  }
  const items: { c: FolderCandidate; decision: Decision }[] = [];
  const decisions = new Map<FolderCandidate, Decision>();
  // pre is the assessment of a candidate from this very list: its row (the directory is the listed one) and its decision
  const pre = (c: FolderCandidate): Assessment => ({ found: { session: c.session, nativeId: c.session.id, cwd: c.session.root }, decision: decisions.get(c) as Decision });
  for (const c of candidates) {
    const decision = c.link.harness === 'claudecode' ? await decideFor(deps, ep.value, c.session, c.session.id) : decide(c.session);
    decisions.set(c, decision);
    items.push({ c, decision });
  }
  const plan = planFolder(items);
  switch (plan.kind) {
    case 'none':
      return;
    case 'offer': {
      const label = LABEL_ATTACH + sessionLabel(plan.c);
      const choice = await deps.choose('Cirak: ' + plan.c.link.harness + ' session ' + plan.c.session.id + ' of this folder is idle and can be attached as a writer.', [label]);
      if (choice === label) await attachFlow(deps, ep.value, plan.c.link, pre(plan.c));
      return;
    }
    case 'pick': {
      const list = plan.list.map((c) => ({ label: sessionLabel(c), description: pickDescription(c, decisions.get(c)) }));
      const i = await deps.pick(list, 'Cirak: sessions of this folder (attaching asks for confirmation first)');
      if (i === undefined || !Number.isInteger(i) || i < 0 || i >= plan.list.length) return;
      await attachFlow(deps, ep.value, plan.list[i].link, pre(plan.list[i]));
      return;
    }
    case 'watch':
      await attachFlow(deps, ep.value, plan.c.link, pre(plan.c));
      return;
  }
}

// ---- the real binding (only this part touches the vscode module) --------------------------------------------------------------------------------

// A minimal view of the vscode API this extension uses, so the file needs no type package. Nothing here can run a shell command.
interface VSCode {
  window: {
    registerUriHandler(h: { handleUri(uri: { query: string }): void }): { dispose(): void };
    showWarningMessage(message: string, options: { modal: boolean }, ...items: string[]): Promise<string | undefined>;
    showInformationMessage(message: string, ...items: string[]): Promise<string | undefined>;
    showErrorMessage(message: string): Promise<unknown>;
    showInputBox(options: { prompt: string }): Promise<string | undefined>;
    showQuickPick<T extends { label: string; description: string }>(items: T[], options: { placeHolder: string; ignoreFocusOut: boolean }): Promise<T | undefined>;
    createTerminal(options: TerminalOptions): { show(): void };
    withProgress<T>(
      options: { location: number; title: string; cancellable: boolean },
      task: (progress: { report(value: { message: string }): void }, token: { isCancellationRequested: boolean }) => Promise<T>,
    ): Promise<T>;
  };
  ProgressLocation: { Notification: number };
  workspace: {
    getConfiguration(section: string): { get<T>(key: string, fallback: T): T };
    isTrusted: boolean;
    workspaceFolders: readonly { uri: { scheme: string; fsPath: string } }[] | undefined;
    onDidGrantWorkspaceTrust(listener: () => void): { dispose(): void };
  };
  env: { openExternal(uri: unknown): Promise<boolean> };
  commands: { registerCommand(id: string, fn: () => void): { dispose(): void } };
  Uri: { parse(s: string): unknown };
}

export function bind(
  vscode: VSCode,
  files: FileApi,
  fetchJson: (url: string) => Promise<unknown>,
  fetchSocketJson: (socketPath: string, path: string) => Promise<unknown>,
): Deps {
  const cfg = () => vscode.workspace.getConfiguration('cirakAttach');
  return {
    settings: () => ({
      consoleUrl: cfg().get('consoleUrl', ''),
      consoleSocket: cfg().get('consoleSocket', ''),
      opencodeBinary: cfg().get('opencodeBinary', ''),
      opencodeUrl: cfg().get('opencodeUrl', ''),
      opencodeUsername: cfg().get('opencodeUsername', ''),
      opencodePasswordFile: cfg().get('opencodePasswordFile', ''),
      claudeBinary: cfg().get('claudeBinary', ''),
      claudeConfigDir: cfg().get('claudeConfigDir', ''),
    }),
    fetchJson,
    fetchSocketJson,
    files,
    confirm: async (m) => (await vscode.window.showWarningMessage(m, { modal: true }, 'Attach as writer')) === 'Attach as writer',
    choose: (m, items) => vscode.window.showInformationMessage(m, ...items),
    pick: async (items, placeHolder) => {
      const indexed = items.map((it, i) => ({ label: it.label, description: it.description, i }));
      const got = await vscode.window.showQuickPick(indexed, { placeHolder, ignoreFocusOut: true });
      return got === undefined ? undefined : got.i;
    },
    sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
    progress: (title, task) =>
      vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title, cancellable: true }, (p, token) =>
        task(
          (message) => p.report({ message }),
          () => token.isCancellationRequested,
        ),
      ),
    error: (m) => void vscode.window.showErrorMessage(m),
    openExternal: (u) => void vscode.env.openExternal(vscode.Uri.parse(u)),
    createTerminal: (o) => vscode.window.createTerminal(o),
  };
}

// folderPaths are the open workspace folders on the local file system (the scheme `file`), the only ones a console row can name.
function folderPaths(vscode: VSCode): string[] {
  return (vscode.workspace.workspaceFolders ?? []).filter((f) => f.uri.scheme === 'file').map((f) => f.uri.fsPath);
}

// activate registers the link handler and the paste-link command, and runs the folder check once (D72 item 1). The manifest declares onStartupFinished and
// capabilities.untrustedWorkspaces.supported = false, so VS Code does not activate the extension in Restricted Mode at all; the isTrusted test and the
// trust-grant listener are a second guard that holds even where that declaration is not honoured.
export async function activate(
  context: { subscriptions: { dispose(): void }[] },
  vscode: VSCode,
  files: FileApi,
  fetchJson: (url: string) => Promise<unknown>,
  fetchSocketJson: (socketPath: string, path: string) => Promise<unknown>,
): Promise<void> {
  const deps = bind(vscode, files, fetchJson, fetchSocketJson);
  context.subscriptions.push(vscode.window.registerUriHandler({ handleUri: (uri) => void handleLink(deps, uri.query) }));
  context.subscriptions.push(
    vscode.commands.registerCommand('cirakAttach.attach', async () => {
      const text = await vscode.window.showInputBox({ prompt: 'Paste the deep link (or its query) of the session' });
      if (text === undefined) return;
      const q = text.includes('?') ? text.slice(text.indexOf('?') + 1) : text;
      await handleLink(deps, q.split('#')[0]);
    }),
  );
  if (vscode.workspace.isTrusted) return handleFolders(deps, folderPaths(vscode));
  let ran = false;
  const sub = vscode.workspace.onDidGrantWorkspaceTrust(() => {
    if (ran || !vscode.workspace.isTrusted) return;
    ran = true;
    sub.dispose();
    void handleFolders(deps, folderPaths(vscode));
  });
  context.subscriptions.push(sub);
}
