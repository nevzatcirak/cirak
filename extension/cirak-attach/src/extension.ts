// ADR-037 slices S1 and S2: the VS Code glue of the "Cirak attach" extension. Everything it does goes through the injected Deps, so a test drives it with a
// fake and records every call. The rules (what may be attached, what the argv is) live in core.ts.
//
// What this file never does: it never runs a shell (no sendText, no child process), never calls an interrupt or a release (the console is read with
// GET only), and never opens a writer terminal without the in-extension confirmation.

import {
  buildClaudeAttach,
  buildOpenCodeAttach,
  decide,
  decideClaude,
  detailPath,
  findSession,
  holderOf,
  normalizeLoopbackUrl,
  parseLink,
  readPasswordFile,
  validateClaudeConfig,
} from './core.ts';
import type { AttachConfig, Decision, FileApi, Found, Holder, Link, ListedSession } from './core.ts';

export interface Settings {
  consoleUrl: string; // the console, loopback only (the same server the console forwards for code-server)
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
  files: FileApi;
  // confirm shows the in-extension confirmation and resolves true only on the explicit "attach as writer" choice.
  confirm(message: string): Promise<boolean>;
  // choose shows a banner with the take-over instructions and the labels the operator may pick (ADR-037 S3: open the console detail, or be told when the session is idle);
  // it resolves the picked label, or undefined when the banner was dismissed.
  choose(message: string, labels: string[]): Promise<string | undefined>;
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

interface Assessment {
  found: Found;
  decision: Decision;
}
type Assessed = { ok: true; value: Assessment } | { ok: false; reason: string; cancelled?: boolean };

// assess is the single-writer check of one moment: the console list (and, for a Claude session that reads idle, the scan word of its detail), decided by core.ts.
async function assess(deps: Deps, consoleBase: string, link: Link): Promise<Assessed> {
  const got = await lookup(deps, consoleBase + '/api/state', link);
  if (!got.ok) return got;
  const decision = link.harness === 'claudecode' ? await decideFor(deps, consoleBase, got.value.session, got.value.nativeId) : decide(got.value.session);
  return { ok: true, value: { found: got.value, decision } };
}

// waitUntilIdle polls the console, GET only, until the session decides "attach", the console cannot be read, the decision can no longer resolve by waiting
// (D71 DQ-B), the operator cancels (D71 DQ-C) or the bound is reached. It never offers anything itself: the caller shows the writer confirmation, and re-checks
// once more before the terminal opens. A cancel is seen before each pause and after it, so no request is made once the operator has cancelled (at most one
// pause of POLL_MS passes before the wait notices).
async function waitUntilIdle(deps: Deps, consoleBase: string, link: Link): Promise<Assessed> {
  return deps.progress('Cirak attach: waiting for ' + link.harness + ' session ' + link.session + ' to be idle', async (report, cancelled) => {
    const stopped: Assessed = { ok: false, reason: 'the wait was cancelled', cancelled: true };
    for (let i = 0; i < MAX_POLLS; i++) {
      if (cancelled()) return stopped;
      await deps.sleep(POLL_MS);
      if (cancelled()) return stopped;
      const left = Math.ceil(((MAX_POLLS - i) * POLL_MS) / 60000);
      report('check ' + (i + 1) + ' of ' + MAX_POLLS + ': about ' + left + (left === 1 ? ' minute' : ' minutes') + ' left; Cancel stops the wait and opens nothing');
      const a = await assess(deps, consoleBase, link);
      if (!a.ok) return { ok: false, reason: a.reason + ' (the wait ended)' };
      const d = a.value.decision;
      if (d.kind === 'attach') return a;
      if (!d.wait) return { ok: false, reason: 'the session cannot become attachable by waiting: ' + d.banner + ' (the wait ended)' };
    }
    return { ok: false, reason: 'the session is still busy after ' + (MAX_POLLS * POLL_MS) / 60000 + ' minutes' };
  });
}

function watchText(d: Decision & { kind: 'watch' }): string {
  return d.banner + '\n' + d.takeover.join('\n');
}

// handleLink is the whole flow for one deep link query: the strict link, the console list, the decision; a busy session is watch-only (the console detail, or a bounded wait);
// an idle one needs the in-extension confirmation and a re-check before the terminal opens.
export async function handleLink(deps: Deps, query: string): Promise<void> {
  const parsed = parseLink(query);
  if (!parsed.ok) return deps.error('Cirak attach refused the link: ' + parsed.reason);
  const link = parsed.value;
  const settings = deps.settings();
  const consoleBase = normalizeLoopbackUrl(settings.consoleUrl);
  if (!consoleBase.ok) return deps.error('Cirak attach: cirakAttach.consoleUrl: ' + consoleBase.reason + ' (nothing was opened)');
  const base = consoleBase.value;
  const claude = link.harness === 'claudecode';

  // The console list: the one source of truth (fail closed when it cannot be read).
  let first = await assess(deps, base, link);
  if (!first.ok) return deps.error('Cirak attach: ' + first.reason + ' (no attach and no view was opened)');
  if (first.value.decision.kind === 'watch') {
    // D71 DQ-B: the wait is offered only when waiting can make the session attachable.
    const d = first.value.decision;
    const choice = await deps.choose(watchText(d), d.wait ? [LABEL_DETAIL, LABEL_WAIT] : [LABEL_DETAIL]);
    if (choice === LABEL_DETAIL) deps.openExternal(base + detailPath(link));
    if (choice !== LABEL_WAIT || !d.wait) return;
    const idle = await waitUntilIdle(deps, base, link);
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
  const again = await assess(deps, base, link);
  if (!again.ok) return deps.error('Cirak attach: ' + again.reason + ' (no attach and no view was opened)');
  if (again.value.found.cwd !== first.value.found.cwd) return deps.error('Cirak attach: the session directory changed in the console list (nothing was opened)');
  if (again.value.decision.kind === 'watch') {
    if ((await deps.choose(watchText(again.value.decision), [LABEL_DETAIL])) === LABEL_DETAIL) deps.openExternal(base + detailPath(link));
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

// holderLookup reads the Bridge's single-writer scan word of one Claude session: GET of that session's detail, nothing else. A console that cannot be read
// or answers anything but the three words is "unknown".
async function holderLookup(deps: Deps, consoleBase: string, uuid: string): Promise<Holder> {
  try {
    return holderOf(await deps.fetchJson(consoleBase + '/api/state/session/claudecode/' + uuid), uuid);
  } catch {
    return 'unknown';
  }
}

// decideFor is decideClaude over a fresh scan word, asked only for a session that reads idle and unheld (a busy one is watch-only whatever the scan says, so
// the scan is not run for it).
async function decideFor(deps: Deps, consoleBase: string, s: ListedSession, uuid: string): Promise<Decision> {
  if (decide(s).kind === 'watch') return decide(s);
  return decideClaude(s, await holderLookup(deps, consoleBase, uuid));
}

async function lookup(deps: Deps, stateUrl: string, link: Link) {
  let state: unknown;
  try {
    state = await deps.fetchJson(stateUrl);
  } catch {
    return { ok: false as const, reason: 'the console cannot be reached' };
  }
  return findSession(state, link);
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
    createTerminal(options: TerminalOptions): { show(): void };
    withProgress<T>(
      options: { location: number; title: string; cancellable: boolean },
      task: (progress: { report(value: { message: string }): void }, token: { isCancellationRequested: boolean }) => Promise<T>,
    ): Promise<T>;
  };
  ProgressLocation: { Notification: number };
  workspace: { getConfiguration(section: string): { get<T>(key: string, fallback: T): T } };
  env: { openExternal(uri: unknown): Promise<boolean> };
  commands: { registerCommand(id: string, fn: () => void): { dispose(): void } };
  Uri: { parse(s: string): unknown };
}

export function bind(vscode: VSCode, files: FileApi, fetchJson: (url: string) => Promise<unknown>): Deps {
  const cfg = () => vscode.workspace.getConfiguration('cirakAttach');
  return {
    settings: () => ({
      consoleUrl: cfg().get('consoleUrl', ''),
      opencodeBinary: cfg().get('opencodeBinary', ''),
      opencodeUrl: cfg().get('opencodeUrl', ''),
      opencodeUsername: cfg().get('opencodeUsername', ''),
      opencodePasswordFile: cfg().get('opencodePasswordFile', ''),
      claudeBinary: cfg().get('claudeBinary', ''),
      claudeConfigDir: cfg().get('claudeConfigDir', ''),
    }),
    fetchJson,
    files,
    confirm: async (m) => (await vscode.window.showWarningMessage(m, { modal: true }, 'Attach as writer')) === 'Attach as writer',
    choose: (m, labels) => vscode.window.showInformationMessage(m, ...labels),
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

export function activate(context: { subscriptions: { dispose(): void }[] }, vscode: VSCode, files: FileApi, fetchJson: (url: string) => Promise<unknown>): void {
  const deps = bind(vscode, files, fetchJson);
  context.subscriptions.push(vscode.window.registerUriHandler({ handleUri: (uri) => void handleLink(deps, uri.query) }));
  context.subscriptions.push(
    vscode.commands.registerCommand('cirakAttach.attach', async () => {
      const text = await vscode.window.showInputBox({ prompt: 'Paste the deep link (or its query) of the session' });
      if (text === undefined) return;
      const q = text.includes('?') ? text.slice(text.indexOf('?') + 1) : text;
      await handleLink(deps, q.split('#')[0]);
    }),
  );
}
