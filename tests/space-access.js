import assert from 'node:assert/strict'

async function post(request, url, data) {
  const response = await request.post(url, { data })
  assert.equal(response.status(), 200, await response.text())
  return response.json()
}

export async function settingsChange(request, id, data, base = '') {
  const path = base + '/api/spaces/' + id + '/settings'
  const { preview } = await post(request, path + '/preview', data)
  return post(request, path, { ...data, preview })
}

export function enableSharing(request, base = '') {
  return settingsChange(request, 1, { action: 'profile', visibility: 'private', sharing: true }, base)
}

export async function acceptSpace(client, space) {
  const { available } = await (await client.get('/api/spaces/directory')).json()
  const invite = available.find(entry => entry.id === space)
  assert.ok(invite?.request)
  await post(client, `/api/spaces/${space}/participation`, { action: 'accept', request: invite.request })
}

export async function inviteSpace(manager, client, space, user, action = 'invite') {
  await post(manager, `/api/spaces/${space}/settings`, { action, user })
  await acceptSpace(client, space)
}
