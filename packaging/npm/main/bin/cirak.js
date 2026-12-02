#!/usr/bin/env node
// Launcher of @nevzatcirak/cirak (ADR-026 section 4.3, layout A, slice S3).
//
// Node is a launcher here, never a backend: this file finds the platform package that npm installed through
// optionalDependencies, checks the sha256 of its binary against the digest pinned in binaries.json (written at
// build time from the signed release checksums), and then runs the binary with the same arguments, the same
// stdio, and the exit code and the termination signals passed through unchanged. It makes no network request, runs
// no install script, and never downloads a binary: when no platform package is present it prints the exact
// install.sh command and exits non-zero.
'use strict';

const { spawn } = require('node:child_process');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

const SUPPORTED = ['linux-x64', 'linux-arm64', 'darwin-x64', 'darwin-arm64'];
const SIGNALS = ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGQUIT'];

function fail(message) {
  process.stderr.write('cirak: ' + message + '\n');
  process.exit(1);
}

const pkg = JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'package.json'), 'utf8'));
const installCommand =
  'curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v' + pkg.version + '/install.sh | sh';

const key = process.platform + '-' + process.arch;
if (!SUPPORTED.includes(key)) {
  fail('this platform (' + key + ') has no Cirak binary; supported: ' + SUPPORTED.join(', ') + '.');
}

let binary;
try {
  const manifest = require.resolve('@nevzatcirak/cirak-' + key + '/package.json');
  binary = path.join(path.dirname(manifest), 'bin', 'cirak');
} catch (e) {
  fail(
    'the platform package @nevzatcirak/cirak-' + key + ' is not installed (an install with --no-optional or ' +
      '--omit=optional skips it). Install the binary with:\n  ' + installCommand
  );
}

let pins;
try {
  pins = JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'binaries.json'), 'utf8'));
} catch (e) {
  fail('binaries.json is missing or unreadable, so the binary cannot be verified; reinstall the package.');
}
const want = pins[key];
if (typeof want !== 'string' || !/^[0-9a-f]{64}$/.test(want)) {
  fail('binaries.json holds no sha256 for ' + key + '; reinstall the package.');
}

let info;
try {
  info = fs.lstatSync(binary);
} catch (e) {
  fail('the binary of @nevzatcirak/cirak-' + key + ' is missing; reinstall the package, or install with:\n  ' + installCommand);
}
// What this check does and does not refuse: lstat does not follow links, so a symlink in the leaf position is refused; a hardlink to
// a regular file is a regular file and is NOT refused (nlink is not looked at). The sha256 pin below still holds for
// whatever the path names at that moment. The verify-then-exec is path-based (the file is read, then spawned by path),
// so a process of the same user that can write the package directory has a window between the two; a same-user
// attacker can already run anything as that user, and the pin protects against a replaced or tampered package, not
// against that user.
if (!info.isFile()) {
  fail('the binary of @nevzatcirak/cirak-' + key + ' is not a regular file; refusing to run it.');
}
const hash = crypto.createHash('sha256');
hash.update(fs.readFileSync(binary));
if (hash.digest('hex') !== want) {
  fail('the sha256 of the binary of @nevzatcirak/cirak-' + key + ' does not match the digest this package pins; refusing to run it.');
}

// The handlers are installed BEFORE the child is started, so that there is no moment at which the child runs and a
// signal sent to this process would terminate it instead of being forwarded.
let child = null;
const forward = (signal) => () => {
  try {
    if (child) child.kill(signal);
  } catch (e) {
    // the child is already gone; its exit event follows
  }
};
const handlers = SIGNALS.map((signal) => [signal, forward(signal)]);
for (const [signal, handler] of handlers) {
  process.on(signal, handler);
}
child = spawn(binary, process.argv.slice(2), { stdio: 'inherit' });
child.on('error', (e) => {
  fail('could not start the binary: ' + e.code);
});
child.on('exit', (code, signal) => {
  for (const [name, handler] of handlers) {
    process.removeListener(name, handler);
  }
  if (signal) {
    process.kill(process.pid, signal);
    return;
  }
  process.exit(code === null ? 1 : code);
});
