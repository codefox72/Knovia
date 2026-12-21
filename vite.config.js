import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { defineConfig } from 'vite'
import { entryTranslations } from './scripts/translation-keys.mjs'
import * as english from './web/locales/en.js'
import * as traditional from './web/locales/zh-TW.js'

// Plain imports keep the original dictionary order for reverse menu lookup.
function entryLocales() {
  return {
    name: 'knovia-entry-locales',
    enforce: 'pre',
    transform: {
      filter: { id: /\/web\/locales\/(?:en|zh-TW)\.js\?entry$/ },
      handler(code, id) {
        const dictionary = id.endsWith('/en.js?entry') ? english : traditional
        return entryTranslations(dirname(dirname(id)), dictionary, file => this.addWatchFile(file))
      },
    },
  }
}

// Excalidraw 0.18.1 appends esm.sh in createUrls even when diagrams.js sets
// EXCALIDRAW_ASSET_PATH. Keep its configured sources and omit only that append.
function localExcalidrawFonts() {
  const fallback = 'return r.push(new URL(n,jn.ASSETS_FALLBACK_URL)),r}'
  const mismatch = 'Review Excalidraw 0.18.1 font fallback in vite.config.js before upgrading.'
  let patched = false
  return {
    name: 'knovia-local-excalidraw-fonts',
    apply: 'build',
    enforce: 'pre',
    transform: {
      filter: { id: /\/node_modules\/@excalidraw\/excalidraw\/dist\/prod\/chunk-K2UTITRG\.js$/ },
      handler(code, id) {
        const pkg = JSON.parse(readFileSync(join(dirname(id), '../../package.json'), 'utf8'))
        const local = code.replace(fallback, 'return r}')
        if (pkg.version !== '0.18.1' || local === code || local.includes('.ASSETS_FALLBACK_URL')) {
          this.error(mismatch)
        }
        patched = true
        return local
      },
    },
    buildEnd(error) {
      if (!error && !patched) this.error(mismatch)
    },
  }
}

export default defineConfig({
  base: './',
  plugins: [entryLocales(), localExcalidrawFonts()],
  build: {
    manifest: true,
    rolldownOptions: {
      output: {
        assetFileNames(asset) {
          const office = asset.originalFileNames.some(path => /node_modules\/(?:@js-preview\/|pptx-preview\/)/.test(path))
          return office ? 'assets/office/vendor/[name]-[hash][extname]' : 'assets/[name]-[hash][extname]'
        },
      },
    },
  },
})
