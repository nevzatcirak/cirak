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
import type { AttachConfig, Decision, FileApi, Holder, Link, ListedSession } from './core.ts';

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
  // inform shows a banner with the take-over instructions; it may offer to open the console detail and resolves true when the operator chose that.
  inform(message: string, openDetailLabel: string): Promise<boolean>;
  error(message: string): void;
  openExternal(url: string): void;
  createTerminal(options: TerminalOptions): { show(): void };
}

// handleLink is the whole flow for one deep link query.
export async function handleLink(deps: Deps, query: string): Promise<void> {
  const parsed = parseLink(query);
  if (!parsed.ok) return deps.error('Cirak attach refused the link: ' + parsed.reason);
  const link = parsed.value;
  const settings = deps.settings();
  const consoleBase = normalizeLoopbackUrl(settings.consoleUrl);
  if (!consoleBase.ok) return deps.error('Cirak attach: cirakAttach.consoleUrl: ' + consoleBase.reason + ' (nothing was opened)');
  const stateUrl = consoleBase.value + '/api/state';

  // The console list: the one source of truth (fail closed when it cannot be read).
  const first = await lookup(deps, stateUrl, link);
  if (!first.ok) return deps.error('Cirak attach: ' + first.reason + ' (no attach and no view was opened)');

  if (link.harness === 'claudecode') return handleClaude(deps, link, settings, consoleBase.value, first.value);

  const decision = decide(first.value.session);
  if (decision.kind === 'watch') {
    const open = await deps.inform(decision.banner + '\n' + decision.takeover.join('\n'), 'Open the session detail');
    if (open) deps.openExternal(consoleBase.value + detailPath(link));
    return;
  }

  // Idle: a bare link never opens a writer by itself; the operator confirms first.
  const sure = await deps.confirm('Attach to opencode session ' + link.session + ' as a writer? Cirak and you must not write to it at the same time.');
  if (!sure) return;

  // The check is re-run once before the terminal opens, and the directory is re-checked against the list.
  const again = await lookup(deps, stateUrl, link);
  if (!again.ok) return deps.error('Cirak attach: ' + again.reason + ' (no attach and no view was opened)');
  if (again.value.cwd !== first.value.cwd) return deps.error('Cirak attach: the session directory changed in the console list (nothing was opened)');
  if (decide(again.value.session).kind !== 'attach') {
    const d = decide(again.value.session);
    if (d.kind === 'watch') await deps.inform(d.banner + '\n' + d.takeover.join('\n'), 'Open the session detail');
    return;
  }

  const cfg: AttachConfig = { opencodeBinary: settings.opencodeBinary, opencodeUrl: settings.opencodeUrl, username: settings.opencodeUsername };
  let password = '';
  if (settings.opencodePasswordFile !== '') {
    const pw = readPasswordFile(deps.files, settings.opencodePasswordFile);
    if (!pw.ok) return deps.error('Cirak attach: ' + pw.reason + ' (nothing was opened)');
    password = pw.value;
  }
  const cmd = buildOpenCodeAttach(cfg, again.value.nativeId, again.value.cwd, password);
  if (!cmd.ok) return deps.error('Cirak attach: ' + cmd.reason + ' (nothing was opened)');
  const t = deps.createTerminal({ name: 'OpenCode ' + again.value.nativeId, ...cmd.value });
  t.show();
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

// handleClaude is the Claude Code half of the flow (ADR-037 S2): the same list lookup and confirmation as OpenCode, the extra single-writer check of
// section 4a (no other claude may hold the session), and the closed argv `claude --resume <uuid>`.
async function handleClaude(deps: Deps, link: Link, settings: Settings, consoleBase: string, first: { session: ListedSession; nativeId: string; cwd: string }): Promise<void> {
  const stateUrl = consoleBase + '/api/state';
  const cfg = { claudeBinary: settings.claudeBinary ?? '', claudeConfigDir: settings.claudeConfigDir ?? '' };
  const decision = await decideFor(deps, consoleBase, first.session, first.nativeId);
  if (decision.kind === 'watch') {
    const open = await deps.inform(decision.banner + '\n' + decision.takeover.join('\n'), 'Open the session detail');
    if (open) deps.openExternal(consoleBase + detailPath(link));
    return;
  }
  const valid = validateClaudeConfig(cfg);
  if (!valid.ok) return deps.error('Cirak attach: ' + valid.reason + ' (nothing was opened)');

  const sure = await deps.confirm('Attach to claudecode session ' + first.nativeId + ' as a writer? No other claude may use it at the same time, and Cirak must not run a prompt in it.');
  if (!sure) return;

  // Both checks are re-run once before the terminal opens, and the directory is re-checked against the list.
  const again = await lookup(deps, stateUrl, link);
  if (!again.ok) return deps.error('Cirak attach: ' + again.reason + ' (no attach and no view was opened)');
  if (again.value.cwd !== first.cwd) return deps.error('Cirak attach: the session directory changed in the console list (nothing was opened)');
  const second = await decideFor(deps, consoleBase, again.value.session, again.value.nativeId);
  if (second.kind === 'watch') {
    await deps.inform(second.banner + '\n' + second.takeover.join('\n'), 'Open the session detail');
    return;
  }
  const cmd = buildClaudeAttach(cfg, again.value.nativeId, again.value.cwd);
  if (!cmd.ok) return deps.error('Cirak attach: ' + cmd.reason + ' (nothing was opened)');
  const t = deps.createTerminal({ name: 'Claude ' + again.value.nativeId, ...cmd.value });
  t.show();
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
  };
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
    inform: async (m, label) => (await vscode.window.showInformationMessage(m, label)) === label,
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
