import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdir, mkdtemp, realpath, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium, webkit } from 'playwright'

export async function launchWorkspace(t, {
  backupTarget = false, identityProviders = [], basePath = '', localAnswers, externalAnswers, trustLoopbackProxy = false,
} = {}) {
  const dir = await mkdtemp(join(tmpdir(), 'knovia-nav-'))
  let server
  t.after(async () => {
    try { await stop() } finally { await rm(dir, { recursive: true, force: true }) }
  })
  const binary = join(dir, 'knovia')
  execFileSync('go', ['build', '-o', binary, '.'], { stdio: 'inherit' })
  const listener = createServer()
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve))
  const address = '127.0.0.1:' + listener.address().port
  await new Promise(resolve => listener.close(resolve))
  const baseURL = 'http://' + address
  const destination = backupTarget ? join(await realpath(dir), 'backups') : undefined
  const args = ['-listen', address]
  if (basePath) args.push('-base-path', basePath)
  if (trustLoopbackProxy) args.push('-trusted-proxies', '127.0.0.1/32')
  let dataDir = backupTarget ? join(dir, 'data') : dir
  if (backupTarget || identityProviders.length || localAnswers || externalAnswers) {
    if (backupTarget) await mkdir(destination, { mode: 0o700 })
    const config = join(dir, 'config.json')
    await writeFile(config, JSON.stringify({
      backup_directories: { vault: destination },
      identity_site: identityProviders.length ? 'https://' + address : undefined,
      identity_providers: identityProviders,
      local_answers: localAnswers,
      external_answers: externalAnswers?.config,
    }))
    args.push('-config', config)
  }
  async function stop() {
    if (server?.pid && server.exitCode === null && server.signalCode === null) {
      await new Promise(resolve => { server.once('exit', resolve); server.kill() })
    }
  }
  async function start() {
    server = spawn(binary, [...args, '-data', dataDir], { cwd: dir, env: { ...process.env, ...externalAnswers?.env } })
    let log = ''
    server.stderr.on('data', bytes => { log = (log + bytes).slice(-2048) })
    await once(server, 'spawn')
    const deadline = performance.now() + 30_000
    while (server.exitCode === null && server.signalCode === null) {
      const remaining = Math.ceil(deadline - performance.now())
      if (remaining <= 0) throw new Error(`Knovia startup timed out after 30s at ${baseURL}\n${log}`)
      const signal = AbortSignal.timeout(Math.min(1000, remaining))
      const ready = await fetch(baseURL + basePath + '/api/session', { signal }).then(async res => {
        await res.text()
        return res.ok
      }).catch(() => false)
      if (ready) return
      const pause = Math.min(100, deadline - performance.now())
      if (pause > 0) await delay(pause)
    }
    throw new Error(`Knovia exited during startup at ${baseURL} (${server.signalCode ?? server.exitCode})\n${log}`)
  }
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
  return { browser, baseURL, basePath, destination, backup }
}

export async function testWorkspace(t, options) {
  const { browser, baseURL, basePath, destination, backup } = await launchWorkspace(t, options)
  const context = await browser.newContext({ baseURL })
  const request = context.request
  const create = async (path, data) => {
    const response = await request.post(path, { data })
    assert.equal(response.status(), 201, await response.text())
    return response.json()
  }
  await create(basePath + '/api/setup', { defaultLanguage: 'zh-CN', name: '作者', email: 'author@example.test', password: 'navigation test password' })
  return { browser, baseURL, context, request, create, destination, backup }
}
