import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import * as build from '../scripts/prepare-assets.mjs'

test('release validation rejects changes to the HTML, scripts, and compressed copies', t => {
  const root = mkdtempSync(join(tmpdir(), 'knovia-assets-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  mkdirSync(join(root, 'assets'))
  mkdirSync(join(root, '.vite'))
  const file = 'assets/main-12345678.js'
  const script = 'const x = 1;\n'.repeat(200)
  const entry = `<script type="module" src="./${file}"></script>`
  writeFileSync(join(root, 'index.html'), entry)
  writeFileSync(join(root, file), script)
  writeFileSync(join(root, '.vite/manifest.json'), JSON.stringify({ 'index.html': { file, isEntry: true } }))
  build.prepareAssets(root)
  assert.equal(typeof build.verifyAssets, 'function')
  build.verifyAssets(root)
  writeFileSync(join(root, file), 'stale')
  assert.throws(() => build.verifyAssets(root), /main-12345678/)
  writeFileSync(join(root, file), script)
  writeFileSync(join(root, 'index.html'), 'stale')
  assert.throws(() => build.verifyAssets(root), /index.html/)
  writeFileSync(join(root, 'index.html'), entry)
  rmSync(join(root, 'gzip'), { recursive: true })
  assert.throws(() => build.verifyAssets(root), /gzip/)
})
