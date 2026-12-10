// Builds the pinned .vsix of the "Cirak attach" extension (ADR-037 S0/S1, D66 Q7) with no package manager and no network.
//
//   node build.mjs            build dist/cirak-attach-<version>.vsix and print its sha256
//   node build.mjs --check    build and compare with PINNED.json (exit 1 on a difference)
//   node build.mjs --pin      build and rewrite PINNED.json
//
// TypeScript is erased with node:module's stripTypeScriptTypes (Node 22.13 or later), the ES module syntax of the closed set of forms used in src/ is
// rewritten to CommonJS, and the archive is written with fixed timestamps, sorted entries and no compression, so the same sources give the same bytes.
// It needs Node only to build; the default Go build never runs it.

import { createHash } from 'node:crypto';
import { Script } from 'node:vm';
import { mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { execFileSync } from 'node:child_process';

const here = dirname(fileURLToPath(import.meta.url));
const sha = (b) => createHash('sha256').update(b).digest('hex');

// toCommonJS handles exactly the module forms src/ uses and refuses anything else, so a new form cannot ship unnoticed.
export function toCommonJS(code, file) {
  const names = [];
  let out = code
    .replace(/^import\s+\*\s+as\s+(\w+)\s+from\s+'([^']+)';?$/gm, (_, ns, spec) => `const ${ns} = require('${spec.replace(/\.ts$/, '.js')}');`)
    .replace(/^import\s+\{([^}]*)\}\s+from\s+'([^']+)';?$/gm, (_, list, spec) => `const {${list.replace(/(\w+)\s+as\s+(\w+)/g, '$1: $2')}} = require('${spec.replace(/\.ts$/, '.js')}');`)
    .replace(/^export\s+(async\s+)?function\s+(\w+)/gm, (_, a, n) => {
      names.push(n);
      return `${a ?? ''}function ${n}`;
    })
    .replace(/^export\s+const\s+(\w+)/gm, (_, n) => {
      names.push(n);
      return `const ${n}`;
    });
  if (/^\s*(import|export)\s/m.test(out)) throw new Error(file + ': an import/export form the build does not rewrite');
  out = '"use strict";\n' + out + (names.length ? '\n' + names.map((n) => `exports.${n} = ${n};`).join('\n') + '\n' : '');
  new Script(out, { filename: file }); // the emitted file must parse as a CommonJS script
  return out;
}

function files() {
  const out = new Map();
  for (const f of readdirSync(join(here, 'src')).filter((n) => n.endsWith('.ts')).sort()) {
    const src = readFileSync(join(here, 'src', f), 'utf8');
    const js = toCommonJS(stripTypeScriptTypes(src, { mode: 'strip' }), f);
    out.set('extension/out/' + f.replace(/\.ts$/, '.js'), Buffer.from(js));
  }
  out.set('extension/package.json', readFileSync(join(here, 'package.json')));
  out.set('extension.vsixmanifest', Buffer.from(manifest(JSON.parse(readFileSync(join(here, 'package.json'), 'utf8')))));
  out.set('[Content_Types].xml', Buffer.from('<?xml version="1.0" encoding="utf-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension=".json" ContentType="application/json"/><Default Extension=".js" ContentType="application/javascript"/><Default Extension=".vsixmanifest" ContentType="text/xml"/></Types>'));
  return out;
}

function manifest(p) {
  return `<?xml version="1.0" encoding="utf-8"?><PackageManifest Version="2.0.0" xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011"><Metadata><Identity Language="en-US" Id="${p.name}" Version="${p.version}" Publisher="${p.publisher}"/><DisplayName>${p.displayName}</DisplayName><Description xml:space="preserve">${p.description}</Description></Metadata><Installation><InstallationTarget Id="Microsoft.VisualStudio.Code" Version="${p.engines.vscode}"/></Installation><Assets><Asset Type="Microsoft.VisualStudio.Code.Manifest" Path="extension/package.json" Addressable="true"/></Assets></PackageManifest>`;
}

const crcTable = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();
const crc32 = (b) => {
  let c = 0xffffffff;
  for (const x of b) c = crcTable[(c ^ x) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
};

// zip writes a STORED archive with the DOS date 1980-01-01 and entries in sorted order.
export function zip(entries) {
  const parts = [];
  const central = [];
  let offset = 0;
  for (const name of [...entries.keys()].sort()) {
    const data = entries.get(name);
    const nm = Buffer.from(name);
    const h = Buffer.alloc(30);
    h.writeUInt32LE(0x04034b50, 0);
    h.writeUInt16LE(20, 4);
    h.writeUInt16LE(0x0800, 6);
    h.writeUInt16LE(0, 8);
    h.writeUInt16LE(0, 10);
    h.writeUInt16LE(0x21, 12);
    h.writeUInt32LE(crc32(data), 14);
    h.writeUInt32LE(data.length, 18);
    h.writeUInt32LE(data.length, 22);
    h.writeUInt16LE(nm.length, 26);
    parts.push(h, nm, data);
    const c = Buffer.alloc(46);
    c.writeUInt32LE(0x02014b50, 0);
    c.writeUInt16LE(20, 4);
    c.writeUInt16LE(20, 6);
    c.writeUInt16LE(0x0800, 8);
    c.writeUInt16LE(0, 10);
    c.writeUInt16LE(0, 12);
    c.writeUInt16LE(0x21, 14);
    c.writeUInt32LE(crc32(data), 16);
    c.writeUInt32LE(data.length, 20);
    c.writeUInt32LE(data.length, 24);
    c.writeUInt16LE(nm.length, 28);
    c.writeUInt32LE(offset, 42);
    central.push(c, nm);
    offset += 30 + nm.length + data.length;
  }
  const cd = Buffer.concat(central);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(entries.size, 8);
  end.writeUInt16LE(entries.size, 10);
  end.writeUInt32LE(cd.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...parts, cd, end]);
}

export function build() {
  const entries = files();
  const vsix = zip(entries);
  const sources = {};
  for (const f of readdirSync(join(here, 'src')).filter((n) => n.endsWith('.ts')).sort()) sources['src/' + f] = sha(readFileSync(join(here, 'src', f)));
  sources['package.json'] = sha(readFileSync(join(here, 'package.json')));
  sources['build.mjs'] = sha(readFileSync(join(here, 'build.mjs')));
  return { vsix, sha256: sha(vsix), sources, nodeMajor: Number(process.versions.node.split('.')[0]) };
}

if (import.meta.url === 'file://' + process.argv[1]) {
  const mode = process.argv[2] ?? '';
  const b = build();
  const pinFile = join(here, 'PINNED.json');
  if (mode === '--pin') {
    writeFileSync(pinFile, JSON.stringify({ vsix: 'cirak-attach-0.1.0.vsix', sha256: b.sha256, nodeMajor: b.nodeMajor, sources: b.sources }, null, 2) + '\n');
    console.log('pinned', b.sha256);
  } else if (mode === '--check') {
    const pin = JSON.parse(readFileSync(pinFile, 'utf8'));
    if (pin.sha256 !== b.sha256) {
      console.error('the built .vsix', b.sha256, 'is not the pinned', pin.sha256);
      process.exit(1);
    }
    console.log('ok', b.sha256);
  } else {
    mkdirSync(join(here, 'dist'), { recursive: true });
    writeFileSync(join(here, 'dist', 'cirak-attach-0.1.0.vsix'), b.vsix);
    let commit = 'unknown';
    try {
      commit = execFileSync('git', ['-C', here, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim();
    } catch {}
    // The provenance of this build: who built it (this script, this Node), from which commit, with which source hashes. It is written beside the
    // artifact and is not part of it, so the content hash does not depend on the commit.
    writeFileSync(join(here, 'dist', 'PROVENANCE.json'), JSON.stringify({ builder: 'extension/cirak-attach/build.mjs', node: process.version, commit, sha256: b.sha256, sources: b.sources }, null, 2) + '\n');
    console.log(b.sha256);
  }
}
