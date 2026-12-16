import assert from 'node:assert/strict'
import { createServer } from 'node:net'

export async function smtpInbox(t) {
  const messages = []
  const relay = createServer(socket => {
    let buffer = ''
    let message
    socket.setEncoding('utf8')
    socket.write('220 test relay\r\n')
    socket.on('data', chunk => {
      buffer += chunk
      let end
      while ((end = buffer.indexOf('\r\n')) !== -1) {
        const line = buffer.slice(0, end)
        buffer = buffer.slice(end + 2)
        if (message) {
          if (line === '.') {
            messages.push(message.join('\r\n'))
            message = undefined
            socket.write('250 accepted\r\n')
          } else message.push(line)
        } else if (line === 'DATA') {
          message = []
          socket.write('354 send message\r\n')
        } else if (line === 'QUIT') {
          socket.end('221 goodbye\r\n')
        } else {
          socket.write('250 OK\r\n')
        }
      }
    })
  })
  await new Promise((resolve, reject) => relay.listen(0, '127.0.0.1', resolve).once('error', reject))
  t.after(() => new Promise(resolve => relay.close(resolve)))
  return { port: relay.address().port, messages }
}

export function readAccountLink(relay, purpose) {
  const email = relay.messages.shift()?.replaceAll('=\r\n', '').replaceAll('=3D', '=')
  const link = email?.match(new RegExp('https?://[^\\s]+#' + purpose + '=[a-f0-9]{64}'))?.[0]
  assert.ok(link, 'expected ' + purpose + ' email')
  return new URL(link)
}

export async function memberInviter(t, request, baseURL) {
  const relay = await smtpInbox(t)
  const config = await request.put('/api/admin/smtp', { data: {
    host: '127.0.0.1', port: relay.port, security: 'none', from: 'knovia@example.test', baseURL,
  } })
  assert.equal(config.status(), 200, await config.text())
  return { relay, async add({ name, email, password, clientIP }) {
    const invite = await request.post('/api/admin', { data: { action: 'invite', email } })
    assert.equal(invite.status(), 200, await invite.text())
    const link = readAccountLink(relay, 'invite')
    const token = new URLSearchParams(link.hash.slice(1)).get('invite')
    const headers = clientIP ? { 'X-Real-IP': clientIP } : undefined
    const accept = await request.post('/api/account/invitation', { headers, data: { token, name, password } })
    assert.equal(accept.status(), 201, await accept.text())
    return (await request.get('/api/admin')).json()
  } }
}
