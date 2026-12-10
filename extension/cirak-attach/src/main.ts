// The entry point VS Code loads: it binds the real vscode module, the file system and fetch to the extension's Deps.
import * as fs from 'node:fs';
import { activate as run } from './extension.ts';

export function activate(context: { subscriptions: { dispose(): void }[] }): void {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const vscode = require('vscode');
  const files = {
    stat: (p: string) => {
      const s = fs.statSync(p);
      return { isFile: s.isFile(), size: s.size, mode: s.mode, uid: s.uid };
    },
    read: (p: string) => fs.readFileSync(p, 'utf8'),
    uid: () => (typeof process.getuid === 'function' ? process.getuid() : -1),
  };
  const fetchJson = async (url: string): Promise<unknown> => {
    const res = await fetch(url, { method: 'GET', redirect: 'error', signal: AbortSignal.timeout(5000) });
    if (!res.ok) throw new Error('status ' + res.status);
    return res.json();
  };
  run(context, vscode, files, fetchJson);
}

export function deactivate(): void {}
