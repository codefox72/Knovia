import assert from 'node:assert/strict'
import { test } from 'node:test'
import { testWorkspace } from './test-workspace.js'

test('name the official page, rename and follow its version link beyond 100 snapshots', { timeout: 55000 }, async t => {
  const { context, request, create, baseURL } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '发布记录' })
  const path = '/api/pages/' + doc.id
  const page = await context.newPage()
  page.setDefaultTimeout(6000)
  await page.addInitScript(() => Object.defineProperty(navigator, 'clipboard', {
    value: { writeText: text => { window.copied = text } },
  }))
  const history = page.getByRole('dialog', { name: '版本历史', exact: true })
  const edit = page.getByRole('dialog', { name: '命名版本', exact: true })
  const button = (parent, name) => parent.getByRole('button', { name, exact: true })
  const open = async () => {
    await button(page, '更多').click()
    await page.getByRole('menuitem', { name: '版本历史' }).click()
  }
  const url = '/?page=' + doc.id
  await page.goto(url)
  await open()
  await button(history, '保存当前正式版并命名').press('Enter')
  await edit.getByLabel('版本名称').fill('交付 V1')
  await edit.getByLabel('版本说明').fill('首批验收')
  await edit.getByLabel('长期保留').check()
  await button(edit, '保存版本名').press('Enter')
  await history.getByText('首批验收', { exact: true }).waitFor()
  await history.getByText(/管理员长期保留/).waitFor()
  await button(history, '复制版本链接').click()
  await page.waitForFunction(() => window.copied)
  const copied = await page.evaluate(() => window.copied)
  const [v] = await (await request.get(path + '/history')).json()
  assert.equal(copied, baseURL + url + '&version=' + v.ID)
  await page.setViewportSize({ width: 375, height: 720 })
  await button(history, '编辑版本信息').press('Enter')
  await edit.getByLabel('版本名称').fill('签收 V1')
  await button(edit, '保存版本名').press('Enter')
  await history.locator('.history-index').getByText('签收 V1', { exact: true }).waitFor()
  assert.equal(await history.evaluate(el => el.scrollWidth <= el.clientWidth && el.querySelector('.history-view').clientHeight > 50), true)
  await page.goto('about:blank')
  let current = await (await request.get(path)).json()
  for (let i = 0; i <= 100; i++) {
    const result = await request.put(path, { data: {
      revision: current.revision, epoch: current.epoch, title: '后续修订 ' + i, html: '<p>新内容 ' + i + '</p>', source: true,
    } })
    assert.equal(result.status(), 200)
    current = await result.json()
  }
  assert.equal((await (await request.get(path + '/history')).json()).some(item => item.ID === v.ID), false)
  await page.setViewportSize({ width: 1200, height: 800 })
  await page.goto(url)
  await open()
  await button(history, '命名').click()
  await edit.getByLabel('版本名称').fill('签收 V1')
  await button(edit, '保存版本名').click()
  await edit.getByRole('alert').filter({ hasText: '本页已有同名版本' }).waitFor()
  assert.equal(await edit.getByLabel('版本名称').inputValue(), '签收 V1')
  await page.keyboard.press('Escape')
  await history.locator('.history-index').getByText('签收 V1', { exact: true }).click()
  await history.getByRole('heading', { name: doc.title }).waitFor()
  await page.goto(copied)
  await history.getByRole('heading', { name: doc.title }).waitFor()
  await history.locator('.history-index').getByText('签收 V1', { exact: true }).waitFor()
  assert.doesNotMatch(await history.locator('.history-view').innerText(), /新内容/)
  await button(history, '编辑版本信息').click()
  await edit.getByLabel('长期保留').uncheck()
  await button(edit, '保存版本名').click()
  await edit.waitFor({ state: 'hidden' })
  assert.equal(await history.getByText(/管理员长期保留/).count(), 0)
  await button(history, '编辑版本信息').click()
  await button(edit, '移除名称').click()
  await edit.waitFor({ state: 'hidden' })
  assert.equal(await history.getByText('签收 V1', { exact: true }).count(), 0)
  await page.goto(url + '&version=999999999')
  await page.getByText('该版本不存在或你没有历史查看权限。').waitFor()
  assert.equal(await history.count(), 0)
})

test('version requests follow the live dialog, the last selection and the saved snapshot ID', { timeout: 45000 }, async t => {
  const { context, create } = await testWorkspace(t)
  const doc = await create('/api/pages', { space: 1, title: '当前正式版' })
  const path = '/api/pages/' + doc.id + '/history'
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  const snapshot = (id, title) => ({
    ID: id, Revision: doc.revision, Created: 1770000000, Title: title, Author: '作者', HTML: '<p>' + title + '</p>',
  })
  let saved, gate
  const current = { ...doc, abilities: ['read', 'history', 'properties'] }
  await page.route('**' + path + '/label', async route => {
    saved = route.request().postDataJSON()
    await route.fulfill({ json: { id: 40, label: { name: saved.name, revision: 1 } } })
  })
  await page.route('**' + path + '?*', async route => {
    const version = Number(new URL(route.request().url()).searchParams.get('version'))
    if (version === 10) await gate.promise
    const selected = version ? snapshot(version, version === 40 ? '刚保存的正式版' : '快照 ' + version)
      : saved ? snapshot(41, '并发保存的新版本') : snapshot(30, '同修订号的导入版本')
    await route.fulfill({ json: { userId: 1, current, currentSnapshot: saved ? 41 : 0, versions: [selected],
      olderLabels: version ? [] : [{ ID: 10, Revision: 0, Name: '先点' }, { ID: 11, Revision: 1, Name: '后点' }] } })
  })
  const history = page.getByRole('dialog', { name: '版本历史', exact: true })
  const open = async () => {
    await page.getByRole('button', { name: '更多', exact: true }).click()
    await page.getByRole('menuitem', { name: '版本历史' }).click()
    await history.getByText('先点', { exact: true }).waitFor()
  }
  const delayFirst = async () => {
    gate = Promise.withResolvers()
    const requested = page.waitForRequest(request => request.url().endsWith('&version=10'))
    await history.getByText('先点', { exact: true }).click()
    await requested
  }
  const finishFirst = async () => {
    const response = page.waitForResponse(response => response.url().endsWith('&version=10'))
    gate.resolve()
    await (await response).finished()
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  }
  await page.goto('/?page=' + doc.id)
  await open()
  await delayFirst()
  await history.getByText('后点', { exact: true }).click()
  await history.getByRole('heading', { name: '快照 11' }).waitFor()
  await finishFirst()
  assert.equal(await history.count(), 1)
  assert.equal(await page.locator('.history-toolbar h3').textContent(), '快照 11')
  await page.keyboard.press('Escape')
  await open()
  await delayFirst()
  await page.keyboard.press('Escape')
  await history.waitFor({ state: 'hidden' })
  await finishFirst()
  assert.equal(await history.count(), 0)
  await open()
  await history.getByRole('button', { name: '保存当前正式版并命名' }).click()
  const edit = page.getByRole('dialog', { name: '命名版本' })
  await edit.getByLabel('版本名称').fill('验收')
  await edit.getByRole('button', { name: '保存版本名' }).click()
  await history.getByRole('heading', { name: '刚保存的正式版' }).waitFor()
  assert.equal(saved.userId, 1)
})
