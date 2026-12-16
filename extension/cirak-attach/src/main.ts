// The entry point VS Code loads: it binds the real vscode module, the file system and the bounded GET reads of the console (a loopback URL or the dashboard
// socket, src/transport.ts) to the extension's Deps.
import * as fs from 'node:fs';
import { activate as run } from './extension.ts';
import { getJsonOverSocket, getJsonOverUrl, realSocketFs } from './transport.ts';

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
  // the folder check may wait on a notification: it is not returned, so VS Code does not hold the activation (and the command) until it is answered
  void run(context, vscode, files, (url: string) => getJsonOverUrl(url), (socketPath: string, path: string) => getJsonOverSocket(realSocketFs, socketPath, path));
}

export function deactivate(): void {}
