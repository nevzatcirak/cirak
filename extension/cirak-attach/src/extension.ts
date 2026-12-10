// ADR-037 slice S1: the VS Code glue of the "Cirak attach" extension. Everything it does goes through the injected Deps, so a test drives it with a
// fake and records every call. The rules (what may be attached, what the argv is) live in core.ts.
//
// What this file never does: it never runs a shell (no sendText, no child process), never calls an interrupt or a release (the console is read with
// GET only), and never opens a writer terminal without the in-extension confirmation.

import {
  buildOpenCodeAttach,
  decide,
  detailPath,
  findSession,
  normalizeLoopbackUrl,
  parseLink,
  readPasswordFile,
} from './core.ts';
import type { AttachConfig, FileApi, Link } from './core.ts';

export interface Settings {
  consoleUrl: string; // the console, loopback only (the same server the console forwards for code-server)
  opencodeBinary: string;
  opencodeUrl: string; // harness.opencode.url
  opencodeUsername: string;
  opencodePasswordFile: string; // harness.opencode.password_file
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
