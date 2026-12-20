// Run after npm run build. Use a fresh isolated store, never a running workspace.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { testWorkspace } from '../tests/test-workspace.js'

const rounds = Number(process.env.KNOVIA_PERF_ROUNDS || 30)
const limits = { cold: 1300, warm: 800, navigate: 400, edit: 400 }
const viewport = { width: 1440, height: 900 }

async function ready(page, id, action = '') {
  return page.evaluate(({ id, action }) => {
    const start = action ? performance.now() : 0
    if (action) document.querySelector(action).click()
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

async function measure(browser, baseURL, storageState, first, second) {
  const context = await browser.newContext({ baseURL, storageState, viewport })
  try {
    const page = await context.newPage()
    const cdp = await context.newCDPSession(page)
    await cdp.send('Network.enable')
    await cdp.send('Network.emulateNetworkConditions', {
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
    const bytes = files.reduce((sum, file) => sum + file.size, 0)
    assert.ok(files.length >= 4 && bytes > 0 && bytes <= 500000, 'workspace JS and CSS bytes ' + bytes)
    await page.goto('about:blank')
    const warm = await open()
    const cached = await assets()
    assert.deepEqual(cached.map(file => file.name).sort(), files.map(file => file.name).sort())
    assert.ok(cached.every(file => file.transferred === 0), 'workspace assets re-downloaded')
    const navigate = await ready(page, second, '.tree-link[title="操作手册2"]')
    await delay(240)
    const edit = await ready(page, second, '.mode-switch')
    return { cold, warm, navigate, edit, bytes }
  } finally {
    await context.close()
  }
}

test('authenticated desktop, 80 ms delay, 10/5 Mbps', async t => {
  assert.ok(Number.isSafeInteger(rounds) && rounds > 0)
  const { browser, baseURL, context, request, create } = await testWorkspace(t)
  const pages = []
  for (let i = 1; i <= 20; i++) {
    const doc = await create('/api/pages', { title: '操作手册' + i, space: 1 })
    pages.push(doc.id)
    if (i > 3) continue
    const paragraphs = Array.from({ length: i === 3 ? 1200 : 40 }, (_, j) =>
      `文档${i} 第${j + 1}段 在本地创建的性能测试样本，用于比较首屏和页面切换。`)
    const saved = await request.put('/api/pages/' + doc.id, {
      data: { title: doc.title, html: paragraphs.map(p => '<p>' + p + '</p>').join(''), body: paragraphs.join('\n') },
    })
    assert.ok(saved.ok(), await saved.text())
  }
  const session = await context.storageState()
  const samples = []
  const failed = []
  for (let i = 1; i <= rounds; i++) {
    try {
      const result = await measure(browser, baseURL, session, pages[0], pages[1])
      console.log('round', i, result)
      samples.push(result)
    } catch (error) {
      console.error('round', i, error.message)
      failed.push(i)
      if (failed.length === 3) break
    }
  }
  const report = Object.entries(limits).map(([action, limit]) => {
    const ms = samples.map(s => s[action]).sort((a, b) => a - b)
    const median = (ms[Math.floor((ms.length - 1) / 2)] + ms[Math.floor(ms.length / 2)]) / 2
    return { action, median, p95: ms[Math.ceil(ms.length * 0.95) - 1], limit }
  })
  console.log('Chromium', browser.version(), 'ms, successes', samples.length, 'failures', failed.length)
  console.table(report)
  assert.deepEqual(failed, [])
  assert.deepEqual(report.filter(({ median, limit }) => median > limit), [])
})
