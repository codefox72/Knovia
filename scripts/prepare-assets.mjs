import { createHash } from 'node:crypto'
import { mkdirSync, readdirSync, readFileSync, unlinkSync, writeFileSync } from 'node:fs'
import { join, relative, sep } from 'node:path'
import { gzipSync } from 'node:zlib'

const digest = bytes => createHash('sha256').update(bytes).digest('base64url')

function compressible(path) {
  // Draw.io includes a large library of optional templates and standalone
  // viewers. Only duplicate the scripts and styles on the embedded editor path.
  if (path.startsWith('assets/drawio/')) {
    return /^assets\/drawio\/js\/(bootstrap|(?:app|stencils|extensions|shapes-[\d-]+)\.min)\.js$/.test(path) ||
      path.endsWith('.css')
  }
  return /\.(js|css|svg|json|html)$/i.test(path)
}

// Vite's output graph, not the filename alone, determines which URLs are immutable.
// Keep the compressed representations outside the public /assets/ namespace.
export function prepareAssets(root) {
  const viteIndex = join(root, '.vite/manifest.json')
  const manifest = JSON.parse(readFileSync(viteIndex, 'utf8'))
  const generated = new Set(Object.values(manifest).flatMap(item => [
    item.file, ...(item.css || []), ...(item.assets || []),
  ]))
  const index = {}
  const compressed = join(root, 'gzip')
  mkdirSync(compressed, { recursive: true })
  for (const entry of readdirSync(join(root, 'assets'), { recursive: true, withFileTypes: true })) {
    if (!entry.isFile()) continue
    const file = join(entry.parentPath, entry.name)
    const path = relative(root, file).split(sep).join('/')
    const bytes = readFileSync(file)
    const asset = { tag: digest(bytes) }
    if (generated.has(path) && /-[\w-]{8}\.[a-z0-9]+$/i.test(path)) asset.immutable = true
    // Small Vite chunks can be on the critical path through modulepreload.
    // Keep the size floor for the thousands of copied viewer assets.
    if ((generated.has(path) || bytes.length >= 1024) && compressible(path)) {
      const gzip = gzipSync(bytes, { level: 9 })
      if (gzip.length < bytes.length) {
        asset.gzip = digest(gzip)
        writeFileSync(join(compressed, asset.gzip), gzip)
      }
    }
    index[path] = asset
  }
  for (const name of generated) {
    if (!index[name]) throw new Error(`Missing Vite asset: ${name}`)
  }
  if (!manifest['index.html']?.isEntry) throw new Error('Missing Vite entry point')
  index['index.html'] = { tag: digest(readFileSync(join(root, 'index.html'))) }
  writeFileSync(join(root, 'static.json'), JSON.stringify(index))
  // Vite's intermediate manifest can contain absolute paths on the build host.
  unlinkSync(viteIndex)
}

// Verify on the build machine, before embedding. Startup only parses the index.
export function verifyAssets(root) {
  const index = JSON.parse(readFileSync(join(root, 'static.json'), 'utf8'))
  if (!index['index.html']) throw new Error('Missing index.html in build manifest')
  for (const [path, asset] of Object.entries(index)) {
    if (digest(readFileSync(join(root, path))) !== asset.tag) throw new Error(`Stale asset: ${path}`)
    if (asset.gzip && digest(readFileSync(join(root, 'gzip', asset.gzip))) !== asset.gzip) {
      throw new Error(`Stale gzip asset: ${path}`)
    }
  }
}
