// Run after npm run build. Use a fresh isolated store, never a running workspace.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { testWorkspace } from '../tests/test-workspace.js'

const rounds = Number(process.env.KNOVIA_PERF_ROUNDS || 30)
const limits = { cold: 1300, warm: 800, navigate: 400, edit: 400 }
const profile = process.env.KNOVIA_PERF_PROFILE || 'desktop'
assert.ok(['desktop', 'mobile', 'long'].includes(profile), 'Choose desktop, mobile or long')
const network = process.env.KNOVIA_PERF_NETWORK || 'throttled'
assert.ok(['throttled', 'loopback'].includes(network), 'Choose throttled or loopback')
const throttled = network === 'throttled'
const networkLabel = throttled ? '80 ms delay, 10/5 Mbps' : 'unthrottled loopback'
const mobile = profile === 'mobile'
const viewport = mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 }
const paragraphsPerPage = profile === 'long' ? 1200 : 40

async function ready(page, id, action = '') {
  // The article can render before the tree. Measure from the click, after the control appears.
  if (action) await page.locator(action).waitFor({ state: 'visible', timeout: 20000 })
  return page.evaluate(({ id, action }) => {
    const control = action && document.querySelector(action)
    if (action && !control) throw new Error('Control disappeared before click: ' + action)
    const start = action ? performance.now() : 0
    if (control) control.click()
    return new Promise((resolve, reject) => {
      const timeout = setTimeout(() => reject(new Error('Document did not become ready')), 20000)
      function check() {
        const selector = 'article[data-page="' + id + '"] .tiptap' + (action === '.mode-switch' ? '[contenteditable=true]' : '')
        const content = document.querySelector(selector)
        if (!content?.clientHeight || !content.textContent.includes('第1段')) return requestAnimationFrame(check)
        requestAnimationFrame(() => requestAnimationFrame(() => {
          clearTimeout(timeout)
          resolve(Math.round(performance.now() - start))
        }))
      }
      check()
    })
  }, { id, action })
}

// A synthetic text insertion on an isolated offline client. Check both
// visible text and the local draft before counting the next two frames.
// The edits must not change the server fixture for subsequent rounds.
async function firstInput(context, page, id, epoch, htmlBase) {
  await context.setOffline(true)
  const editor = page.locator('article .tiptap[contenteditable=true]')
  assert.equal(await editor.locator(':scope > p').count(), paragraphsPerPage)
  await editor.focus()
  await editor.evaluate((node, key) => {
    const probe = '输入样本'
    window.probeReady = new Promise((resolve, reject) => {
      const timeout = setTimeout(() => reject(new Error('Input or draft was not observed')), 10000)
      node.addEventListener('beforeinput', () => {
        const start = performance.now()
        const check = () => {
          if (!node.textContent.includes(probe) || !JSON.parse(localStorage.getItem(key))?.text.includes(probe)) {
            return requestAnimationFrame(check)
          }
          requestAnimationFrame(() => {
            clearTimeout(timeout)
            resolve(Math.round(performance.now() - start))
          })
        }
        requestAnimationFrame(check)
      }, { once: true })
    })
  }, `knovia-draft:1:${id}:${epoch}${htmlBase ? `:html:${htmlBase}` : ''}`)
  await page.keyboard.insertText('输入样本')
  return page.evaluate(() => window.probeReady)
}

async function measure(browser, baseURL, storageState, first, { id: second, epoch, htmlBase }) {
  const context = await browser.newContext({ baseURL, storageState, viewport, isMobile: mobile, hasTouch: mobile })
  try {
    const page = await context.newPage()
    const cdp = await context.newCDPSession(page)
    if (mobile) await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 })
    await cdp.send('Network.enable')
    if (throttled) await cdp.send('Network.emulateNetworkConditions', {
      offline: false, latency: 80, downloadThroughput: 1250000, uploadThroughput: 625000,
    })
    const open = async () => {
      await page.goto('/?page=' + first, { waitUntil: 'commit' })
      const ms = await ready(page, first)
      await delay(240)
      return ms
    }
    const cold = await open()
    const assets = () => page.evaluate(() => performance.getEntriesByType('resource')
      .filter(entry => /\/assets\/[^?]+\.(?:css|js)$/.test(entry.name))
      .map(entry => ({ name: entry.name, size: entry.encodedBodySize, transferred: entry.transferSize })))
    const files = await assets()
    if (profile === 'long') {
      const bytes = await page.evaluate(id => {
        const entry = performance.getEntriesByType('resource').find(item =>
          new URL(item.name).pathname === '/api/pages/' + id)
        return entry && { encoded: entry.encodedBodySize, decoded: entry.decodedBodySize }
      }, first)
      assert.ok(bytes && bytes.encoded > 0 && bytes.encoded < bytes.decoded, 'expected compression of the long fixture')
      console.log('document JSON', bytes)
    }
    const bytes = files.reduce((sum, file) => sum + file.size, 0)
    assert.ok(files.length >= 4 && bytes > 0 && bytes <= 500000, 'workspace JS and CSS bytes ' + bytes)
    await page.goto('about:blank')
    const warm = await open()
    const cached = await assets()
    assert.deepEqual(cached.map(file => file.name).sort(), files.map(file => file.name).sort())
    assert.ok(cached.every(file => file.transferred === 0), 'workspace assets re-downloaded')
    if (mobile) {
      await page.getByRole('button', { name: '导航', exact: true }).tap()
    }
    const navigate = await ready(page, second, '.tree-link[title="操作手册2"]')
    await delay(240)
    const edit = await ready(page, second, '.mode-switch')
    const result = { cold, warm, navigate, edit, bytes }
    if (profile !== 'desktop') result.input = await firstInput(context, page, second, epoch, htmlBase)
    return result
  } finally {
    await context.close()
  }
}

test(`authenticated ${profile} ${viewport.width}×${viewport.height}, ${paragraphsPerPage} paragraphs, ${networkLabel}`, async t => {
  assert.ok(Number.isSafeInteger(rounds) && rounds > 0)
  const { browser, baseURL, context, request, create } = await testWorkspace(t)
  const pages = []
  for (let i = 1; i <= 20; i++) {
    const doc = await create('/api/pages', { title: '操作手册' + i, space: 1 })
    if (i > 3) continue
    const paragraphs = Array.from({ length: i === 3 ? 1200 : paragraphsPerPage }, (_, j) =>
      `文档${i} 第${j + 1}段 在本地创建的性能测试样本，用于比较首屏和页面切换。`)
    const saved = await request.put('/api/pages/' + doc.id, {
      data: { title: doc.title, html: paragraphs.map(p => '<p>' + p + '</p>').join(''), body: paragraphs.join('\n') },
    })
    assert.ok(saved.ok(), await saved.text())
    const { id, epoch, htmlBase } = await saved.json()
    pages.push({ id, epoch, htmlBase })
  }
  const session = await context.storageState()
  const samples = []
  const failed = []
  for (let i = 1; i <= rounds; i++) {
    try {
      const result = await measure(browser, baseURL, session, pages[0].id, pages[1])
      console.log('round', i, result)
      samples.push(result)
    } catch (error) {
      console.error('round', i, error.message)
      failed.push(i)
      if (failed.length === 3) break
    }
  }
  const actions = Object.keys(limits)
  if (profile !== 'desktop') actions.push('input')
  const report = actions.map(action => {
    const ms = samples.map(s => s[action]).sort((a, b) => a - b)
    const median = (ms[Math.floor((ms.length - 1) / 2)] + ms[Math.floor(ms.length / 2)]) / 2
    const item = { action, median, p95: ms[Math.ceil(ms.length * 0.95) - 1] }
    if (profile === 'desktop' && throttled) item.limit = limits[action]
    return item
  })
  console.log('Chromium', browser.version(), 'ms, successes', samples.length, 'failures', failed.length)
  console.table(report)
  assert.deepEqual(failed, [])
  assert.deepEqual(report.filter(({ median, limit }) => limit != null && median > limit), [])
})
