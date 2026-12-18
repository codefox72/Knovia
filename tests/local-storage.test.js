import assert from 'node:assert/strict'
import { test } from 'node:test'
import { forgetSpace, migrateBrowserStorage, readLastPage, readLastSpace, recentSpaceIDs, saveLastPage, saveLastSpace } from '../web/local-storage.js'

test('Knovia keeps drafts and display preferences saved before the rename', () => {
  const entries = new Map([
    ['wenku-draft/docs:4:7:2', '{"text":"原有草稿"}'],
    ['knovia-draft/docs:4:7:2', '{"text":"当前草稿"}'],
    ['wenku-draft/docs:4:8:1', '{"text":"独立草稿"}'],
    ['wenku-theme', 'dark'],
    ['knovia-theme', 'light'],
    ['wenku-full-width/docs:4:7', '1'],
    ['unrelated', 'untouched'],
  ])
  const storage = {
    get length() { return entries.size },
    key: index => [...entries.keys()][index],
    getItem: key => entries.get(key) ?? null,
    setItem: (key, value) => entries.set(key, value),
    removeItem: key => entries.delete(key),
  }

  migrateBrowserStorage(storage)
  const renamed = Object.fromEntries(entries)
  assert.deepEqual(renamed, {
    'knovia-draft/docs:4:7:2': '{"text":"当前草稿"}',
    'knovia-draft/docs:4:7:2:previous-1': '{"text":"原有草稿"}',
    'knovia-draft/docs:4:8:1': '{"text":"独立草稿"}',
    'knovia-full-width/docs:4:7': '1',
    'knovia-theme': 'light',
    unrelated: 'untouched',
  })
  migrateBrowserStorage(storage)
  assert.deepEqual(Object.fromEntries(entries), renamed)
})

test('recent spaces are ordered, bounded and scoped to an account and workspace', () => {
  const map = new Map()
  const storage = { getItem: key => map.get(key), setItem: (key, value) => map.set(key, value) }
  for (const id of [1, 2, 3, 4, 3]) saveLastSpace(storage, '/docs', 1, id)
  assert.deepEqual(recentSpaceIDs(storage, '/docs', 1), [3, 4, 2])
  assert.deepEqual(recentSpaceIDs(storage, '/docs', 2), [])
  assert.deepEqual(recentSpaceIDs(storage, '/other', 1), [])
})

test('forgetting a space only clears its navigation preferences for this account', () => {
  const map = new Map([['knovia-draft/docs:1:7:2', '草稿']])
  const storage = { getItem: key => map.get(key), setItem: (key, value) => map.set(key, value), removeItem: key => map.delete(key) }
  for (const space of [1, 2]) {
    saveLastSpace(storage, '/docs', 1, space)
    saveLastPage(storage, '/docs', 1, space, space + 5)
  }
  saveLastSpace(storage, '/docs', 2, 2)
  saveLastPage(storage, '/other', 1, 2, 4)
  forgetSpace(storage, '/docs', 1, 1)
  assert.equal(readLastSpace(storage, '/docs', 1), 2)
  assert.equal(readLastPage(storage, '/docs', 1, 1), 0)
  assert.equal(readLastPage(storage, '/docs', 1, 2), 7)
  assert.deepEqual(recentSpaceIDs(storage, '/docs', 1), [2])
  forgetSpace(storage, '/docs', 1, 2)
  assert.equal(readLastSpace(storage, '/docs', 1), 0)
  assert.deepEqual(recentSpaceIDs(storage, '/docs', 1), [])
  assert.equal(readLastSpace(storage, '/docs', 2), 2)
  assert.equal(readLastPage(storage, '/other', 1, 2), 4)
  assert.equal(map.get('knovia-draft/docs:1:7:2'), '草稿')
})
