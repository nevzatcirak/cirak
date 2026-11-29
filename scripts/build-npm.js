#!/usr/bin/env node
// build-npm.js - assemble the npm packages of a release (ADR-026 section 4.3, layout A, slice S3).
//
//   node scripts/build-npm.js <tag-or-version> <assets-dir> <out-dir>
//
// assets-dir holds the release's four archives (cirak_<os>_<arch>.tar.gz) and checksums.txt, whose Sigstore bundle
// the release workflow has verified before this runs. For each platform the script checks the sha256 of the archive
// against checksums.txt, extracts only the file `cirak`, and builds @nevzatcirak/cirak-<os>-<arch> around it; then it
// builds @nevzatcirak/cirak (the launcher) with binaries.json, the sha256 of each packaged binary, which is the
// digest the launcher checks at run time. Nothing is published, no network is used, no install script is written,
// and an error leaves nothing behind (out-dir must not exist). Every byte this script reads from an archive is
// covered by the sha256 of checksums.txt, which is checked BEFORE the archive is listed or extracted (and whose
// Sigstore signature the workflow has verified before this runs); a size cap on top would only restate that check.
// A member that is not a plain file or a directory (a symlink, a hardlink, a device) is refused.
'use strict';

const { spawnSync } = require('node:child_process');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const ROOT = path.join(__dirname, '..');
const SCOPE = '@nevzatcirak';
const PLATFORMS = [
  { key: 'linux-x64', archive: 'cirak_linux_amd64.tar.gz', os: 'linux', cpu: 'x64' },
  { key: 'linux-arm64', archive: 'cirak_linux_arm64.tar.gz', os: 'linux', cpu: 'arm64' },
  { key: 'darwin-x64', archive: 'cirak_darwin_amd64.tar.gz', os: 'darwin', cpu: 'x64' },
  { key: 'darwin-arm64', archive: 'cirak_darwin_arm64.tar.gz', os: 'darwin', cpu: 'arm64' },
];

class Fail extends Error {}

// die throws, so that the cleanup of main always runs (a process.exit would skip it).
function die(message) {
  throw new Fail(message);
}

function sha256(buffer) {
  return crypto.createHash('sha256').update(buffer).digest('hex');
}

function parseChecksums(file) {
  const out = new Map();
  for (const line of fs.readFileSync(file, 'utf8').split('\n')) {
    if (line.trim() === '') continue;
    const m = /^([0-9a-f]{64}) {2}(\S+)$/.exec(line);
    if (!m) continue; // another line shape (an extra file): not ours to judge
    out.set(m[2], (out.get(m[2]) || []).concat(m[1]));
  }
  return out;
}

// listing returns the members of a tar.gz after refusing anything but plain files and directories.
function listing(archive) {
  const names = spawnSync('tar', ['-tzf', archive], { encoding: 'utf8' });
  const kinds = spawnSync('tar', ['-tvzf', archive], { encoding: 'utf8' });
  if (names.status !== 0 || kinds.status !== 0) die(path.basename(archive) + ' is not a readable tar.gz');
  const members = names.stdout.split('\n').filter((l) => l !== '');
  for (const name of members) {
    if (path.isAbsolute(name) || name.split('/').includes('..')) die(path.basename(archive) + ' has an unsafe member: ' + name);
  }
  for (const line of kinds.stdout.split('\n').filter((l) => l !== '')) {
    if (!/^[-d]/.test(line)) die(path.basename(archive) + ' has a member that is not a plain file or directory: ' + line);
  }
  return members;
}

function main() {
  const [, , rawVersion, assets, outDir] = process.argv;
  if (!rawVersion || !assets || !outDir) die('usage: build-npm.js <tag-or-version> <assets-dir> <out-dir>');
  const version = rawVersion.replace(/^v/, '');
  if (!/^[0-9]+\.[0-9]+\.[0-9]+$/.test(version)) die('not a release version: ' + rawVersion + ' (want vMAJOR.MINOR.PATCH)');
  if (fs.existsSync(outDir)) die('out-dir exists: ' + outDir);

  const sums = parseChecksums(path.join(assets, 'checksums.txt'));
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'cirak-npm-'));
  const staged = [];
  try {
    for (const p of PLATFORMS) {
      const listed = sums.get(p.archive) || [];
      if (listed.length !== 1) die('checksums.txt lists ' + p.archive + ' ' + listed.length + ' times, want exactly once');
      const archive = path.join(assets, p.archive);
      let data;
      try {
        data = fs.readFileSync(archive);
      } catch (e) {
        die('missing archive ' + p.archive);
      }
      if (sha256(data) !== listed[0]) die('the sha256 of ' + p.archive + ' does not match checksums.txt');
      const members = listing(archive);
      if (members.filter((m) => m === 'cirak').length !== 1) die(p.archive + ' must hold exactly one top-level file named cirak');
      const dir = path.join(work, p.key);
      fs.mkdirSync(dir);
      const x = spawnSync('tar', ['-xzf', archive, '-C', dir, '--no-same-owner', 'cirak']);
      if (x.status !== 0) die('could not extract cirak from ' + p.archive);
      const bin = path.join(dir, 'cirak');
      if (!fs.lstatSync(bin).isFile()) die('the cirak member of ' + p.archive + ' is not a regular file');
      staged.push({ ...p, bin, digest: sha256(fs.readFileSync(bin)) });
    }

    const license = fs.readFileSync(path.join(ROOT, 'LICENSE'));
    const repository = { type: 'git', url: 'git+https://github.com/nevzatcirak/cirak.git' };
    fs.mkdirSync(outDir, { recursive: true });
    const summary = [];

    for (const p of staged) {
      const name = SCOPE + '/cirak-' + p.key;
      const dir = path.join(outDir, 'cirak-' + p.key);
      fs.mkdirSync(path.join(dir, 'bin'), { recursive: true });
      fs.copyFileSync(p.bin, path.join(dir, 'bin', 'cirak'));
      fs.chmodSync(path.join(dir, 'bin', 'cirak'), 0o755);
      fs.writeFileSync(path.join(dir, 'LICENSE'), license);
      fs.writeFileSync(
        path.join(dir, 'README.md'),
        '# ' + name + '\n\nThe ' + p.key + ' binary of Cirak. Install `' + SCOPE + '/cirak` instead; it depends on this package.\n'
      );
      const manifest = {
        name,
        version,
        description: 'The ' + p.key + ' binary of Cirak (installed through ' + SCOPE + '/cirak)',
        license: 'Apache-2.0',
        homepage: 'https://github.com/nevzatcirak/cirak',
        repository,
        os: [p.os],
        cpu: [p.cpu],
        files: ['bin/cirak', 'README.md', 'LICENSE'],
        publishConfig: { access: 'public' },
      };
      fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify(manifest, null, 2) + '\n');
      summary.push({ name, version, sha256: p.digest });
    }

    const main = JSON.parse(fs.readFileSync(path.join(ROOT, 'packaging', 'npm', 'main', 'package.json'), 'utf8'));
    main.version = version;
    main.optionalDependencies = {};
    const pins = {};
    for (const p of staged) {
      main.optionalDependencies[SCOPE + '/cirak-' + p.key] = version;
      pins[p.key] = p.digest;
    }
    const mdir = path.join(outDir, 'cirak');
    fs.mkdirSync(path.join(mdir, 'bin'), { recursive: true });
    fs.copyFileSync(path.join(ROOT, 'packaging', 'npm', 'main', 'bin', 'cirak.js'), path.join(mdir, 'bin', 'cirak.js'));
    fs.chmodSync(path.join(mdir, 'bin', 'cirak.js'), 0o755);
    fs.copyFileSync(path.join(ROOT, 'packaging', 'npm', 'main', 'README.md'), path.join(mdir, 'README.md'));
    fs.writeFileSync(path.join(mdir, 'LICENSE'), license);
    fs.writeFileSync(path.join(mdir, 'binaries.json'), JSON.stringify(pins, null, 2) + '\n');
    fs.writeFileSync(path.join(mdir, 'package.json'), JSON.stringify(main, null, 2) + '\n');
    summary.push({ name: main.name, version, sha256: '(launcher)' });

    for (const s of summary) process.stdout.write(s.name + '@' + s.version + '  ' + s.sha256 + '\n');
  } catch (e) {
    fs.rmSync(outDir, { recursive: true, force: true });
    throw e;
  } finally {
    fs.rmSync(work, { recursive: true, force: true });
  }
}

try {
  main();
} catch (e) {
  if (!(e instanceof Fail)) throw e;
  process.stderr.write('build-npm.js: ' + e.message + '\n');
  process.exit(1);
}
