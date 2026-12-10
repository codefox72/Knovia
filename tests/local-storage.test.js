import assert from 'node:assert/strict'
import { test } from 'node:test'
import { migrateBrowserStorage } from '../web/local-storage.js'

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
