import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdir, mkdtemp, realpath, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'

export async function testWorkspace(t, { backupTarget = false, identityProviders = [] } = {}) {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-nav-'))
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createServer()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const address = '127.0.0.1:' + listener.address().port
  await new Promise(resolve => listener.close(resolve))
  const baseURL = 'http://' + address
  const destination = backupTarget ? join(await realpath(dir), 'backups') : undefined
  const args = ['-listen', address]
  let dataDir = backupTarget ? join(dir, 'data') : dir
  if (backupTarget || identityProviders.length) {
    if (backupTarget) await mkdir(destination, { mode: 0o700 })
    const config = join(dir, 'config.json')
    await writeFile(config, JSON.stringify({
      backup_directories: { vault: destination },
      identity_site: identityProviders.length ? 'https://' + address : undefined,
      identity_providers: identityProviders,
    }))
    args.push('-config', config)
  }
  let server
  async function stop() {
    if (server.exitCode === null && server.signalCode === null) {
      await new Promise(resolve => { server.once('exit', resolve); server.kill() })
    }
  }
  async function start() {
    server = spawn(binary, [...args, '-data', dataDir], { cwd: dir })
    for (let attempt = 0; ; attempt++) {
      if (server.exitCode !== null || attempt >= 100) throw new Error('Knovia startup failed')
      if (await fetch(baseURL + '/api/session').then(res => res.ok).catch(() => false)) break
      await delay(100)
    }
  }
  t.after(async () => {
    await stop()
    await rm(dir, { recursive: true, force: true })
  })
  await start()
  async function backup() {
    const zip = join(destination, 'snapshot.zip')
    await stop()
    execFileSync(binary, ['-data', dataDir, '-backup', zip], { cwd: dir })
    await start()
    return async () => {
      await stop()
      const target = join(await mkdtemp(join(dir, 'restore-')), 'workspace')
      execFileSync(binary, ['-restore-backup', zip, '-into', target], { cwd: dir })
      dataDir = join(target, 'data')
      await start()
    }
  }
  const browser = process.env.KNOVIA_BROWSER === 'webkit'
    ? await webkit.launch()
    : await chromium.launch({ executablePath: process.env.KNOVIA_CHROME || undefined })
  t.after(() => browser.close())
  const context = await browser.newContext({ baseURL })
  const request = context.request
  const create = async (path, data) => {
    const response = await request.post(path, { data })
    assert.equal(response.status(), 201, await response.text())
    return response.json()
  }
  await create('/api/setup', { defaultLanguage: 'zh-CN', name: '作者', email: 'author@example.test', password: 'navigation test password' })
  return { browser, baseURL, context, request, create, destination, backup }
}
