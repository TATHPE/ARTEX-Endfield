// Reproducible Windows desktop build for ARTEX Endfield shell.
//
// Pipeline:
//   1. Read version from web/package.json (single source) and sync shell/package.json.
//   2. Sync latest shell icon into web app icon/favicon sources, run Next static build,
//      and copy web/out -> server/webui/dist.
//   3. Build windows/amd64 backend with embedui and version metadata via go build.
//   4. Assemble clean payload/ from build/payload runtime pieces + fresh skills/docs,
//      excluding runtime state (pgdata/pglog/config.json/jwt.key/data/logs), and assert
//      required MSVC DLLs, pg binaries, node and REA entry exist.
//   5. Run offline electron-builder (nsis x64) and assert the packaged resources are
//      complete and free of secrets/runtime data.

import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const shellDir = path.resolve(__dirname, '..');
const repoRoot = path.resolve(shellDir, '..');
const projectRoot = path.resolve(repoRoot, '..');

function parseArgs(argv) {
  const out = {};
  for (let i = 2; i < argv.length; i++) {
    const a = argv[i];
    if (a.startsWith('--') && i + 1 < argv.length) {
      out[a.slice(2)] = argv[++i];
    } else if (a.startsWith('--')) {
      out[a.slice(2)] = true;
    }
  }
  return out;
}

const args = parseArgs(process.argv);

// BEGIN resolvePayloadSrc
// Base runtime markers required in a payload --src directory. Resolved and
// validated BEFORE any web/Go build runs so a missing base fails in milliseconds.
function resolvePayloadSrc(explicitSrc, pathsCfg) {
  const markers = [
    'pgsql/bin/pg_ctl.exe',
    'pgsql/bin/initdb.exe',
    'pgsql/bin/postgres.exe',
    'pgsql/bin/vcruntime140.dll',
    'pgsql/bin/vcruntime140_1.dll',
    'pgsql/bin/msvcp140.dll',
    'node/node.exe',
    'rea/node_modules/rea-agents/scripts/rea.mjs',
  ];
  const missing = (dir) => markers.filter((m) => !fs.existsSync(path.join(dir, ...m.split('/'))));
  const fmtList = (arr) => arr.map((m) => '    - ' + m).join('\n');

  if (explicitSrc) {
    const p = path.resolve(explicitSrc);
    if (!fs.existsSync(p) || !fs.statSync(p).isDirectory()) {
      throw new Error(`--src directory does not exist: ${p}`);
    }
    const m = missing(p);
    if (m.length) {
      throw new Error(`--src 指定的目录缺少必要底座文件（不回退到其他目录）：\n${p}\n缺少：\n${fmtList(m)}`);
    }
    return p;
  }

  const tried = [];
  for (const c of pathsCfg.candidates) {
    const dir = path.resolve(c);
    const m = missing(dir);
    if (!m.length) return dir;
    tried.push(`  - ${dir}（缺 ${m.length} 项：${m.slice(0, 2).join(', ')}${m.length > 2 ? ' ...' : ''}）`);
  }
  throw new Error(
    '未找到可用的默认打包底座目录（已删除的旧 build/payload 不会再用作默认）。请传 --src <含 pgsql/node/rea 的底座目录>。\n已尝试候选：\n' +
      tried.join('\n'),
  );
}
// END resolvePayloadSrc

let payloadSrc;
try {
  payloadSrc = resolvePayloadSrc(args.src, {
    candidates: [
      path.join(projectRoot, 'build', 'shell', 'dist', 'win-unpacked', 'resources'),
      path.join(shellDir, 'dist', 'win-unpacked', 'resources'),
      path.join(projectRoot, 'build', 'payload'),
    ],
  });
} catch (e) {
  die(e.message);
}
const outDir = path.resolve(args.out || path.join(shellDir, 'dist'));
const payloadDir = path.join(repoRoot, 'payload');
console.log(`[build-desktop] resolved payload base (--src) = ${payloadSrc}`);

function log(msg) {
  console.log(`[build-desktop] ${msg}`);
}
function die(msg) {
  console.error(`[build-desktop] ERROR: ${msg}`);
  process.exit(1);
}
function sha256(file) {
  return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}
function run(cmd, cmdArgs, opts = {}) {
  const env = { ...process.env, ...(opts.env || {}) };
  delete env.ELECTRON_RUN_AS_NODE;
  const r = spawnSync(cmd, cmdArgs, {
    stdio: 'inherit',
    cwd: opts.cwd || repoRoot,
    env,
  });
  if (r.error) die(`spawn failed ${cmd}: ${r.error.message}`);
  if (r.status !== 0) die(`${cmd} ${cmdArgs.join(' ')} exited with ${r.status}`);
}
function mustExist(p, label) {
  if (!fs.existsSync(p)) die(`missing required ${label || 'file'}: ${p}`);
}
function walkFiles(root) {
  const out = [];
  if (!fs.existsSync(root)) return out;
  for (const ent of fs.readdirSync(root, { withFileTypes: true })) {
    const p = path.join(root, ent.name);
    if (ent.isDirectory()) out.push(...walkFiles(p));
    else out.push(p);
  }
  return out;
}

// 1. Version single source: web/package.json -> shell/package.json
const webPkgPath = path.join(repoRoot, 'web', 'package.json');
const webPkg = JSON.parse(fs.readFileSync(webPkgPath, 'utf8'));
const version = String(args.version || webPkg.version).trim();
if (!version) die('version is empty');
const shellPkgPath = path.join(shellDir, 'package.json');
const shellPkg = JSON.parse(fs.readFileSync(shellPkgPath, 'utf8'));
if (shellPkg.version !== version) {
  shellPkg.version = version;
  fs.writeFileSync(shellPkgPath, JSON.stringify(shellPkg, null, 2) + '\n');
  log(`synced shell/package.json version -> ${version}`);
}
log(`build version = ${version}; payload source = ${payloadSrc}`);

// 2. Frontend static build with latest icons as app icon/favicon sources
const buildIco = path.join(shellDir, 'build', 'icon.ico');
const buildPng = path.join(shellDir, 'build', 'icon-1024.png');
mustExist(buildIco, 'shell build/icon.ico');
mustExist(buildPng, 'shell build/icon-1024.png');
fs.copyFileSync(buildIco, path.join(repoRoot, 'web', 'src', 'app', 'favicon.ico'));
fs.copyFileSync(buildPng, path.join(repoRoot, 'web', 'src', 'app', 'icon.png'));

if (!args['skip-web']) {
  const nextBin = path.join(repoRoot, 'web', 'node_modules', 'next', 'dist', 'bin', 'next');
  mustExist(nextBin, 'next build script (run npm ci in web first)');
  log('running next static build...');
  run(process.execPath, [nextBin, 'build'], { cwd: path.join(repoRoot, 'web'), env: { NEXT_EXPORT: '1' } });
  const webOut = path.join(repoRoot, 'web', 'out');
  const serverDist = path.join(repoRoot, 'server', 'webui', 'dist');
  mustExist(path.join(webOut, 'index.html'), 'web/out/index.html');
  fs.rmSync(serverDist, { recursive: true, force: true });
  fs.cpSync(webOut, serverDist, { recursive: true });
  log('copied web/out -> server/webui/dist');
}

// 3. Backend binary build (windows/amd64, embedui)
const tmpBuildDir = path.join(repoRoot, 'dist', 'desktop-build');
fs.mkdirSync(tmpBuildDir, { recursive: true });
const builtArtexExe = path.join(tmpBuildDir, 'artex.exe');
const goRoot = process.env.GOROOT || (fs.existsSync(path.join(projectRoot, 'build', 'go')) ? path.join(projectRoot, 'build', 'go') : '');
const goExe = goRoot ? path.join(goRoot, 'bin', process.platform === 'win32' ? 'go.exe' : 'go') : 'go';
const ldflags = `-s -w -buildid= -X main.version=${version}`;
log(`building backend artex.exe version=${version}...`);
run(goExe, ['build', '-tags', 'embedui', '-trimpath', '-ldflags', ldflags, '-o', builtArtexExe, './cmd/artex'], {
  cwd: repoRoot,
  env: {
    GOROOT: goRoot || process.env.GOROOT || '',
    PATH: (goRoot ? path.join(goRoot, 'bin') + path.delimiter : '') + (process.env.PATH || ''),
    CGO_ENABLED: '0',
    GOOS: 'windows',
    GOARCH: 'amd64',
  },
});
mustExist(builtArtexExe, 'built artex.exe');

// 4. Clean payload assembly into src/payload
mustExist(payloadSrc, 'payload source dir');
log(`assembling clean payload at ${payloadDir}`);
fs.rmSync(payloadDir, { recursive: true, force: true });
fs.mkdirSync(payloadDir, { recursive: true });

const skipRuntimeDirs = (base) => (src) => {
  const rel = path.relative(base, src);
  if (!rel) return true;
  const first = rel.split(path.sep)[0].toLowerCase();
  return !['data', 'pgdata', 'pglog'].includes(first);
};

fs.cpSync(path.join(payloadSrc, 'pgsql'), path.join(payloadDir, 'pgsql'), {
  recursive: true,
  filter: skipRuntimeDirs(path.join(payloadSrc, 'pgsql')),
});
fs.cpSync(path.join(payloadSrc, 'node'), path.join(payloadDir, 'node'), { recursive: true });
fs.mkdirSync(path.join(payloadDir, 'rea'), { recursive: true });
fs.cpSync(path.join(payloadSrc, 'rea', 'node_modules'), path.join(payloadDir, 'rea', 'node_modules'), {
  recursive: true,
});

const artDst = path.join(payloadDir, 'artex');
fs.mkdirSync(artDst, { recursive: true });
const artSrc = path.join(payloadSrc, 'artex');
for (const f of ['start.bat', 'config.example.json', 'artex-llm.env.example', 'shell.json.example', 'artex-pg.ps1', 'artex-run.cmd', 'artex-up.ps1']) {
  const fromRoot = path.join(repoRoot, f);
  const fromPayload = path.join(artSrc, f);
  if (fs.existsSync(fromRoot)) fs.copyFileSync(fromRoot, path.join(artDst, f));
  else if (fs.existsSync(fromPayload)) fs.copyFileSync(fromPayload, path.join(artDst, f));
}
const shotsSrc = fs.existsSync(path.join(repoRoot, 'screenshots'))
  ? path.join(repoRoot, 'screenshots')
  : path.join(artSrc, 'screenshots');
if (fs.existsSync(shotsSrc)) {
  fs.cpSync(shotsSrc, path.join(artDst, 'screenshots'), { recursive: true });
}
mustExist(path.join(repoRoot, 'skills'), 'repo skills directory');
fs.cpSync(path.join(repoRoot, 'skills'), path.join(artDst, 'skills'), { recursive: true });
for (const doc of ['README.md', 'CHANGELOG.md', 'ENDFIELD-THEME.md', 'REA-INTEGRATION.md']) {
  const fromRoot = path.join(repoRoot, doc);
  const fromPayload = path.join(artSrc, doc);
  if (fs.existsSync(fromRoot)) fs.copyFileSync(fromRoot, path.join(artDst, doc));
  else if (fs.existsSync(fromPayload)) fs.copyFileSync(fromPayload, path.join(artDst, doc));
}
fs.copyFileSync(builtArtexExe, path.join(artDst, 'artex.exe'));

for (const forbidden of ['config.json', 'jwt.key', 'data']) {
  if (fs.existsSync(path.join(artDst, forbidden))) die(`forbidden runtime file present in payload/artex: ${forbidden}`);
}
const requiredPayload = [
  'artex/artex.exe',
  'artex/skills',
  'pgsql/bin/pg_ctl.exe',
  'pgsql/bin/initdb.exe',
  'pgsql/bin/postgres.exe',
  'pgsql/bin/vcruntime140.dll',
  'pgsql/bin/vcruntime140_1.dll',
  'pgsql/bin/msvcp140.dll',
  'node/node.exe',
  'rea/node_modules/rea-agents/scripts/rea.mjs',
];
for (const rel of requiredPayload) {
  mustExist(path.join(payloadDir, rel), `payload/${rel}`);
}
log('payload clean checks passed (MSVC DLLs, pg, node, REA, skills, docs all present)');

// 5. Shell node_modules junction for offline reuse
const builderCli = path.join(shellDir, 'node_modules', 'electron-builder', 'cli.js');
if (!fs.existsSync(builderCli)) {
  const reuseModules = path.join(projectRoot, 'build', 'shell', 'node_modules');
  mustExist(path.join(reuseModules, 'electron-builder', 'cli.js'), 'existing build/shell/node_modules electron-builder');
  mustExist(path.join(reuseModules, 'electron', 'dist', 'electron.exe'), 'existing electron dist');
  const nmPath = path.join(shellDir, 'node_modules');
  if (fs.existsSync(nmPath)) fs.rmSync(nmPath, { recursive: true, force: true });
  fs.symlinkSync(reuseModules, nmPath, 'junction');
  log(`linked shell/node_modules -> ${reuseModules}`);
}

log('running electron-builder --win nsis --x64...');
const ebCache = process.env.ELECTRON_BUILDER_CACHE || (fs.existsSync(path.join(projectRoot, 'dev-cache', 'electron-builder')) ? path.join(projectRoot, 'dev-cache', 'electron-builder') : (fs.existsSync('D:\\dev-cache\\electron-builder') ? 'D:\\dev-cache\\electron-builder' : ''));
run(process.execPath, [builderCli, '--win', 'nsis', '--x64', '--config.directories.output=' + outDir], {
  cwd: shellDir,
  env: {
    ELECTRON_BUILDER_CACHE: ebCache || process.env.ELECTRON_BUILDER_CACHE || '',
  },
});

// 6. Post-build assertions
const setupExe = path.join(outDir, `ARTEX-Endfield-Setup-${version}.exe`);
const unpackedDir = path.join(outDir, 'win-unpacked');
const appExe = path.join(unpackedDir, 'ARTEX.exe');
mustExist(setupExe, 'NSIS installer exe');
mustExist(appExe, 'win-unpacked ARTEX.exe');
mustExist(path.join(unpackedDir, 'resources', 'artex', 'artex.exe'), 'packaged backend artex.exe');
mustExist(path.join(unpackedDir, 'resources', 'rea', 'node_modules', 'rea-agents', 'scripts', 'rea.mjs'), 'packaged REA mjs');

if (sha256(path.join(unpackedDir, 'resources', 'artex', 'artex.exe')) !== sha256(builtArtexExe)) {
  die('packaged artex.exe hash differs from freshly built backend binary');
}
const ssFiles = walkFiles(path.join(unpackedDir, 'resources', 'scopesentry')).map((f) => path.relative(path.join(unpackedDir, 'resources', 'scopesentry'), f));
for (const rel of ssFiles) {
  if (rel === '.env' || rel.startsWith('data' + path.sep) || rel === 'data') {
    die(`ScopeSentry runtime data/secret leaked into package: ${rel}`);
  }
}
for (const forbidden of ['config.json', 'jwt.key']) {
  if (fs.existsSync(path.join(unpackedDir, 'resources', 'artex', forbidden))) {
    die(`runtime secret leaked into packaged artex: ${forbidden}`);
  }
}
const sha = sha256(setupExe);
fs.writeFileSync(path.join(outDir, 'SHA256SUMS'), `${sha} *${path.basename(setupExe)}\n`);
log(`BUILD SUCCESS: ${setupExe}`);
console.log(JSON.stringify({
  version,
  setupExe,
  setupSha256: sha,
  appExe,
  unpackedDir,
  scopesentryFiles: ssFiles,
}, null, 2));
