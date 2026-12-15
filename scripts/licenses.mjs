// Collect the notices distributed with this build. The application reads only
// the local index and text files, including when the server has no network.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { brotliDecompressSync } from 'node:zlib'

const read = path => readFileSync(path, 'utf8')
const json = path => JSON.parse(read(path))
const go = (...args) => execFileSync('go', args, { encoding: 'utf8' }).trim()

// Some npm tarballs omit the repository's license file.
const upstream = {
  '@excalidraw/excalidraw': ['Copyright (c) 2020 Excalidraw', 'excalidraw/excalidraw/blob/v0.18.1/LICENSE'],
  '@radix-ui': ['Copyright (c) 2022 WorkOS', 'radix-ui/primitives/blob/main/LICENSE'],
  '@rolldown': ['Copyright (c) 2024-present VoidZero Inc. & Contributors', 'rolldown/rolldown/blob/main/LICENSE'],
  'react-remove-scroll-bar': ['Copyright (c) 2025 Anton Korzunov <thekashey@gmail.com>', 'theKashey/react-remove-scroll-bar/blob/master/LICENSE'],
}

// These distributions put the attribution in source headers, separate from
// the license terms. Read only their headers, not embedded dependencies.
const headers = {
  'detect-libc': ['lib/detect-libc.js'],
  elkjs: ['lib/elk-api.js', 'lib/main.js'],
  pwacompat: ['src/pwacompat.js'],
}

function notices(root, nested = false) {
  const files = []
  function visit(dir) {
    for (const item of readdirSync(dir, { withFileTypes: true })) {
      const path = join(dir, item.name)
      if (nested && item.isDirectory() && item.name !== 'node_modules') visit(path)
      if (item.isFile() && /^(licen[cs]e|notice|copying|ofl)(?:[._-].*)?$/i.test(item.name)) files.push(path)
    }
  }
  visit(root)
  return files.sort().map(path => relative(root, path) + '\n\n' + read(path)).join('\n\n')
}

function attribution(text) {
  const lines = text.split(/\r?\n/).map(line => line.trim().replace(/^[#*>/ ]+/, ''))
  const found = new Set()
  for (const [i, line] of lines.entries()) {
    if (!/^(?:copyright\s+(?:\(c\)|©|\d{4}|OpenJS |jQuery |Node\.js )|©\s*\d{4}|\(c\)\s*\d{4})/i.test(line)) continue
    found.add(line.replaceAll('&lt;', '<').replaceAll('&gt;', '>'))
    // Some projects, including Yjs, put the holders on subsequent lines.
    for (let j = i + 1; lines[j]?.startsWith('- '); j++) found.add(lines[j])
  }
  return [...found].slice(0, 5).join('\n')
}

function npmComponents(add) {
  const { packages } = json('package-lock.json')
  const { dependencies, devDependencies } = packages['']
  const seen = new Set()
  for (const [dir, entry] of Object.entries(packages)) {
    if (!dir || !existsSync(join(dir, 'package.json'))) continue
    const pkg = json(join(dir, 'package.json'))
    const { name, version } = pkg
    const id = name + '@' + version
    if (seen.has(id)) continue
    seen.add(id)
    const direct = dir === 'node_modules/' + name
    const group = entry.dev || (direct && (devDependencies[name] || name === 'vite')) ? 'tools'
      : direct && dependencies[name] ? 'web' : 'indirect'
    let text = notices(dir, true)
    const fallback = upstream[name] || upstream[name.split('/')[0]]
    if (!text && fallback && entry.license === 'MIT') {
      const [owner, source] = fallback
      const mit = read('node_modules/rolldown/LICENSE').replace(/^Copyright .*$/m, owner)
      text = mit + '\nhttps://github.com/' + source
    }
    if (!text && existsSync(join(dir, 'README.md'))) {
      const readme = read(join(dir, 'README.md'))
      const start = readme.search(/^(?:\(The MIT License\)|## License|# 关于授权|Copyright \(c\) 2015 Matt York)/im)
      if (start >= 0) text = readme.slice(start).split(/\n# /)[0]
    }
    const header = (headers[name] || []).map(file =>
      attribution(read(join(dir, file)).split('\n').slice(0, 25).join('\n'))).join('\n')
    let copyright = attribution(text) || header
    if (name === 'dompurify') copyright = read(join(dir, 'dist/purify.es.mjs')).split('\n')[0].split(' | ')[1]
    if (copyright && !text.includes(copyright)) text = copyright + '\n\n' + text
    const license = entry.license || pkg.license || pkg.licenses?.[0]?.type || (/MIT License/i.test(text) ? 'MIT' : '')
    const author = (typeof pkg.author === 'string' ? pkg.author : pkg.author?.name)?.replace(/^微信[:：]\s*/, '')
    add({ name, version, group, license, copyright, author: copyright ? undefined : author,
      url: 'https://www.npmjs.com/package/' + name + '/v/' + version,
      note: name === 'pptx-preview' ? 'npm 标注为 ISC，随包说明另列源码使用条件。' : undefined }, text)
  }
}

function goComponents(add) {
  go('mod', 'download')
  const modules = JSON.parse(go('mod', 'edit', '-json')).Require
  const root = go('env', 'GOROOT')
  const std = read(existsSync(join(root, 'LICENSE')) ? join(root, 'LICENSE') : join(root, '..', 'LICENSE'))
  add({ name: 'Go', version: go('env', 'GOVERSION'), group: 'go', url: 'https://go.dev/',
    copyright: attribution(std), license: 'BSD-3-Clause' }, std)
  for (const { Path: name, Version: version, Indirect } of modules) {
    const dir = go('list', '-m', '-f', '{{.Dir}}', name)
    if (!dir) throw new Error('Go module unavailable: ' + name)
    const text = notices(dir)
    const license = /Permission is hereby granted/i.test(text.split(/\nLICENSE-/)[0]) ? 'MIT'
      : /Redistribution and use/i.test(text) ? (/Neither the name/i.test(text) ? 'BSD-3-Clause' : 'BSD-2-Clause') : ''
    add({ name, version, group: Indirect ? 'indirect' : 'go', license, copyright: attribution(text),
      url: 'https://pkg.go.dev/' + name + '@' + version }, text)
  }
}

// The WOFF2 table directory precedes one Brotli stream. Only the untransformed
// OpenType "name" table (known tag 5) is needed for the embedded font notices.
function fontInfo(path) {
  const b = readFileSync(path)
  let cursor = 48, offset = 0, start
  function base128() {
    let value = 0, byte
    do {
      byte = b[cursor++]
      value = value * 128 + (byte & 127)
    } while (byte & 128)
    return value
  }
  for (let i = 0; i < b.readUInt16BE(12); i++) {
    const flags = b[cursor++], tag = flags & 63
    if (tag === 63) cursor += 4
    const size = base128()
    if (tag === 5) start = offset
    const transformed = tag === 10 || tag === 11 ? flags >> 6 === 0 : flags >> 6 !== 0
    offset += transformed ? base128() : size
  }
  if (start == null) throw new Error('Missing font names: ' + path)
  const names = brotliDecompressSync(b.subarray(cursor, cursor + b.readUInt32BE(20))).subarray(start)
  const u16 = index => names.readUInt16BE(index)
  const fields = {}
  for (let i = 0; i < u16(2); i++) {
    const k = 6 + i * 12, platform = u16(k), id = u16(k + 6)
    if (![0, 5, 13, 14].includes(id)) continue
    const pos = u16(4) + u16(k + 10)
    const decoder = new TextDecoder(platform === 0 || platform === 3 ? 'utf-16be' : 'latin1')
    fields[id] = decoder.decode(names.subarray(pos, pos + u16(k + 8)))
  }
  return fields
}

function fontComponents(assets, add) {
  const root = join(assets, 'excalidraw/fonts')
  const families = readdirSync(root, { withFileTypes: true }).filter(file => file.isDirectory()).map(file => file.name)
  for (const name of [...families, 'KaTeX']) {
    const dir = name === 'KaTeX' ? 'node_modules/katex/dist/fonts' : join(root, name)
    const file = readdirSync(dir).find(f => f.endsWith('.woff2'))
    if (!file) continue
    const info = fontInfo(join(dir, file))
    const text = Object.values(info).join('\n\n')
    add({ name, group: 'fonts', version: info[5]?.split(';')[0].replace(/^Version /, '').trim(),
      license: /SIL Open Font License|sil.org\/OFL/i.test(text) ? 'OFL' : /MIT License/.test(text) ? 'MIT' : '',
      copyright: attribution(info[0]) || info[0],
      url: name === 'KaTeX' ? 'https://github.com/KaTeX/KaTeX' : 'https://github.com/excalidraw/excalidraw' }, text)
  }
}

export function writeLicenses(assets, drawioVersion) {
  const dir = join(assets, 'licenses')
  mkdirSync(dir, { recursive: true })
  const entries = []
  function add(item, text) {
    if (text) {
      item.file = createHash('sha256').update(text).digest('hex').slice(0, 24) + '.txt'
      writeFileSync(join(dir, item.file), text)
    }
    entries.push(item)
  }
  const editor = join(assets, 'drawio')
  const copyright = attribution(read(join(editor, 'js/PreConfig.js')))
  add({ name: 'Draw.io', version: drawioVersion, group: 'web', license: 'Apache-2.0', copyright,
    url: 'https://github.com/jgraph/drawio/releases/tag/' + drawioVersion }, copyright + '\n\n' + notices(editor, true))
  npmComponents(add)
  goComponents(add)
  fontComponents(assets, add)
  entries.sort((a, b) => a.name.localeCompare(b.name, 'en'))
  writeFileSync(join(dir, 'index.json'), JSON.stringify(entries))
  writeFileSync(join(dir, 'knovia.txt'), read('LICENSE'))
  console.log('Component notices:', entries.length)
}
