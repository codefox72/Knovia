import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { createReadStream } from 'node:fs'
import { appendFile, copyFile, cp, mkdir, mkdtemp, rename, rm } from 'node:fs/promises'
import { homedir } from 'node:os'
import { join } from 'node:path'
import { writeLicenses } from './licenses.mjs'
import { prepareAssets } from './prepare-assets.mjs'

// The checksum is the digest published with this asset by GitHub Releases.
const version = 'v32.8.3'
const url = `https://github.com/jgraph/drawio/releases/download/${version}/draw.war`
const checksum = '2aaaa5f736f2db4ab25c24ded49869d00a631856bc7f54bb23a22478fbf65470'

async function verified(path) {
  const hash = createHash('sha256')
  try {
    for await (const chunk of createReadStream(path)) hash.update(chunk)
  } catch (error) {
    if (error.code === 'ENOENT') return false
    throw error
  }
  return hash.digest('hex') === checksum
}

async function releaseArchive() {
  if (process.env.KNOVIA_DRAWIO_WAR) {
    const archive = process.env.KNOVIA_DRAWIO_WAR
    if (!await verified(archive)) throw new Error(`Draw.io ${version} checksum mismatch: ${archive}`)
    return archive
  }

  const cache = join(process.env.XDG_CACHE_HOME || join(homedir(), '.cache'), 'knovia')
  const archive = join(cache, `drawio-${version}.war`)
  if (await verified(archive)) return archive

  await mkdir(cache, { recursive: true })
  const temporary = await mkdtemp(join(cache, '.drawio-download-'))
  try {
    const file = join(temporary, 'draw.war')
    execFileSync('curl', [
      '--fail', '--show-error', '--location', '--retry', '2', '--connect-timeout', '15',
      '--proto', '=https', '--proto-redir', '=https', '--output', file, url,
    ], { stdio: 'inherit' })
    if (!await verified(file)) throw new Error(`Draw.io ${version} checksum mismatch: ${url}`)
    await rename(file, archive)
    return archive
  } finally {
    await rm(temporary, { recursive: true, force: true })
  }
}

const archive = await releaseArchive()
const assets = join(process.argv[2] || 'dist', 'assets')
await mkdir(assets, { recursive: true })
await cp('node_modules/@excalidraw/excalidraw/dist/prod/fonts', join(assets, 'excalidraw/fonts'), { recursive: true })
const temporary = await mkdtemp(join(assets, '.drawio-'))
try {
  // Keep the static editor and its local libraries from the WAR. The servlet,
  // cloud integrations, cache worker, and site-maintenance pages are unused.
  execFileSync('unzip', [
    '-q', archive, '-d', temporary, '-x', 'META-INF/*', 'WEB-INF/*',
    'connect/*', 'js/integrate.min.js', 'monday-app-association.json', 'onedrive3.html',
    'teams.html', 'clear.html', 'service-worker.js*', 'workbox-*.js*',
  ], { stdio: 'inherit' })
  await copyFile('LICENSE', join(temporary, 'LICENSE'))
  await appendFile(join(temporary, 'js', 'PreConfig.js'), `
// Knovia configuration for the bundled editor.
window.DRAWIO_BASE_URL = new URL('.', window.location.href).href.slice(0, -1);
window.DRAWIO_LIGHTBOX_URL = window.DRAWIO_BASE_URL;
window.DRAWIO_VIEWER_URL = window.DRAWIO_BASE_URL + '/js/viewer-static.min.js';
// Keep the embed controls visible while disabling external integrations.
urlParams['stealth'] = '1';
urlParams['pwa'] = '0';
`)
  const target = join(assets, 'drawio')
  await rm(target, { recursive: true, force: true })
  await rename(temporary, target)
} finally {
  await rm(temporary, { recursive: true, force: true })
}
console.log(`Draw.io ${version} → ${assets}/drawio`)
await writeLicenses(assets, version)
await prepareAssets(process.argv[2] || 'dist')
