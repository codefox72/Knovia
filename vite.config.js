import { defineConfig } from 'vite'

export default defineConfig({
  base: './',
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
