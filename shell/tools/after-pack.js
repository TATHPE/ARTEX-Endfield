// electron-builder afterPack hook.
//
// We disable electron-builder's own sign/edit step ("signAndEditExecutable":
// false) because unpacking its winCodeSign bundle needs symlink privileges this
// machine does not have (the bundle ships macOS dylibs as symlinks). The icon and
// version strings are therefore stamped here, with the rcedit that is already in
// the electron-builder cache, before the NSIS installer is produced.
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

function findRcedit() {
  const roots = [];
  if (process.env.ELECTRON_BUILDER_CACHE) {
    roots.push(path.join(process.env.ELECTRON_BUILDER_CACHE, 'Cache', 'winCodeSign'));
    roots.push(path.join(process.env.ELECTRON_BUILDER_CACHE, 'winCodeSign'));
  }
  roots.push(path.join(process.env.LOCALAPPDATA || '', 'electron-builder', 'Cache', 'winCodeSign'));
  for (const root of roots) {
    let entries = [];
    try {
      entries = fs.readdirSync(root, { withFileTypes: true });
    } catch {
      continue;
    }
    for (const entry of entries) {
      if (!entry.isDirectory()) continue;
      const candidate = path.join(root, entry.name, 'rcedit-x64.exe');
      if (fs.existsSync(candidate)) return candidate;
    }
  }
  return null;
}

module.exports = async function afterPack(context) {
  const productName = context.packager.appInfo.productFilename || 'ARTEX';
  const exe = path.join(context.appOutDir, `${productName}.exe`);
  const ico = path.join(context.packager.projectDir, 'build', 'icon.ico');
  const version = context.packager.appInfo.version || '0.3.19';

  if (!fs.existsSync(exe)) {
    throw new Error('[afterPack] executable not found: ' + exe);
  }
  if (!fs.existsSync(ico)) {
    throw new Error('[afterPack] icon not found: ' + ico);
  }
  const rcedit = findRcedit();
  if (!rcedit) {
    throw new Error('[afterPack] rcedit-x64.exe not found in electron-builder cache; refusing to leave default Electron icon');
  }

  execFileSync(
    rcedit,
    [
      exe,
      '--set-icon', ico,
      '--set-version-string', 'FileDescription', 'ARTEX - Autonomous Pentest Console',
      '--set-version-string', 'ProductName', 'ARTEX',
      '--set-version-string', 'CompanyName', 'ARTEX',
      '--set-version-string', 'LegalCopyright', 'AGPL-3.0',
      '--set-file-version', version,
      '--set-product-version', version,
    ],
    { stdio: 'inherit' }
  );
  console.log('[afterPack] stamped icon + version into', exe);
};
