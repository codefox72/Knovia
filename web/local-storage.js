import { isBlockID } from './block-ids.js'

const previousPrefix = 'wenku-'
const prefix = 'knovia-'

export function migrateBrowserStorage(storage) {
  const keys = Array.from({ length: storage.length }, (_, index) => storage.key(index))
  for (const key of keys) {
    if (!key?.startsWith(previousPrefix)) continue
    const suffix = key.slice(previousPrefix.length)
    if (suffix !== 'theme' && !suffix.startsWith('draft') && !suffix.startsWith('full-width')) continue
    try {
      const value = storage.getItem(key)
      if (value === null) continue
      const target = prefix + suffix
      let destination = target
      let existing = storage.getItem(destination)
      if (suffix.startsWith('draft')) {
        for (let copy = 1; existing !== null && existing !== value; copy++) {
          destination = `${target}:previous-${copy}`
          existing = storage.getItem(destination)
        }
      }
      if (existing === null) storage.setItem(destination, value)
      storage.removeItem(key)
    } catch {
      // Keep the original entry if the browser cannot store its replacement.
    }
  }
}

export function isLocalDraftKey(key, path, userID) {
  const scope = `draft${path}:${userID}:`
  return key?.startsWith(prefix + scope) || key?.startsWith(previousPrefix + scope)
}

const lastSpaceKey = (path, userID) => `${prefix}last-space${path}:${userID}`
const lastPageKey = (path, userID, spaceID) => `${prefix}last-page${path}:${userID}:${spaceID}`

function readID(storage, key) {
  try {
    return Number(storage.getItem(key)) || 0
  } catch {
    return 0
  }
}

function saveID(storage, key, id) {
  try {
    storage.setItem(key, String(id))
  } catch {
    // A storage quota or browser policy should not interrupt navigation.
  }
}

export function readLastSpace(storage, path, userID) {
  return readID(storage, lastSpaceKey(path, userID))
}

export function recentSpaceIDs(storage, path, userID) {
  try {
    const ids = JSON.parse(storage.getItem(lastSpaceKey(path, userID) + ':recent'))
    return Array.isArray(ids) ? ids.filter(Number.isSafeInteger).slice(0, 3) : []
  } catch {
    return []
  }
}

export function saveLastSpace(storage, path, userID, spaceID) {
  const key = lastSpaceKey(path, userID)
  saveID(storage, key, spaceID)
  const recent = recentSpaceIDs(storage, path, userID)
  if (recent[0] !== spaceID) {
    const next = [spaceID, ...recent.filter(id => id !== spaceID)].slice(0, 3)
    saveID(storage, key + ':recent', JSON.stringify(next))
  }
}

export function forgetSpace(storage, path, userID, spaceID) {
  const key = lastSpaceKey(path, userID)
  try {
    storage.removeItem(lastPageKey(path, userID, spaceID))
    if (readLastSpace(storage, path, userID) === spaceID) storage.removeItem(key)
    const recent = recentSpaceIDs(storage, path, userID)
    if (recent.includes(spaceID)) {
      const remaining = recent.filter(id => id !== spaceID)
      if (remaining.length) storage.setItem(key + ':recent', JSON.stringify(remaining))
      else storage.removeItem(key + ':recent')
    }
  } catch {
    // Navigation still checks the server's list when browser storage is unavailable.
  }
}

export function readLastPage(storage, path, userID, spaceID) {
  return readID(storage, lastPageKey(path, userID, spaceID))
}

export function saveLastPage(storage, path, userID, spaceID, pageID) {
  saveID(storage, lastPageKey(path, userID, spaceID), pageID)
}

// The server resolves titles and spaces only when the user opens the list.
// Keep the old per-space pointer for the dashboard's Continue reading action.
export function readingHistory(storage, path, userID, now = Date.now) {
  const key = `${prefix}recent-pages${path}:${userID}`
  const lastPrefix = lastPageKey(path, userID, '')
  const maxAge = 30 * 86400000
  let paused = false
  const enabled = () => !paused && readID(storage, key + ':off') !== 1
  const write = items => saveID(storage, key, JSON.stringify(items.slice(0, 50)))

  function pointers() {
    const keys = []
    for (let i = 0; i < storage.length; i++) {
      const name = storage.key(i)
      if (name?.startsWith(lastPrefix) && /^\d+$/.test(name.slice(lastPrefix.length))) keys.push(name)
    }
    return keys
  }

  function forget(ids) {
    try {
      for (const name of pointers()) {
        if (!ids || ids.has(readID(storage, name))) storage.removeItem(name)
      }
    } catch { /* History is optional when storage is unavailable. */ }
  }

  function entries() {
    if (!enabled()) return []
    try {
      const raw = storage.getItem(key)
      const at = now()
      const list = raw === null
        ? pointers().map(name => ({ id: readID(storage, name), at, legacy: true }))
        : JSON.parse(raw)
      if (!Array.isArray(list)) return []
      const seen = new Set()
      const expired = new Set()
      const valid = []
      for (const record of list) {
        const { id, at: time, offset, legacy } = record || {}
        if (!Number.isSafeInteger(id) || id <= 0 || seen.has(id) || !Number.isSafeInteger(time)) continue
        seen.add(id)
        if (time < at - maxAge || time > at + 60000 || valid.length >= 50) {
          expired.add(id)
          continue
        }
        const item = { id, at: time }
        if (legacy === true) item.legacy = true
        if (Number.isFinite(offset) && offset > 0 && offset <= 1) item.offset = offset
        if (isBlockID(record.block) && Number.isSafeInteger(record.inset) && record.inset >= -64) {
          item.block = record.block
          item.inset = record.inset
          if (isBlockID(record.heading)) item.heading = record.heading
        }
        valid.push(item)
      }
      if (expired.size) forget(expired)
      if (raw === null || valid.length !== list.length) write(valid)
      return valid
    } catch { return [] }
  }

  function remove(ids) {
    const items = entries()
    forget(ids)
    write(items.filter(item => !ids.has(item.id)))
  }

  function clear() {
    forget()
    write([])
  }

  return {
    entries, enabled, clear,
    owns(name) { return name === null || name === key || name === key + ':off' },
    setEnabled(value) {
      // Make space for the opt-out flag before writing it. Stay paused in
      // this tab even if storage is completely unavailable.
      paused = true
      try {
        if (value) storage.removeItem(key + ':off')
        else {
          forget()
          storage.removeItem(key)
          storage.setItem(key + ':off', '1')
        }
        const saved = (storage.getItem(key + ':off') === '1') === !value
        paused = !saved
        return saved
      } catch { return false }
    },
    visit({ id, space }) {
      if (!enabled()) return
      const all = entries()
      const previous = all.find(item => item.id === id)
      const next = [{ ...previous, id, at: now(), legacy: undefined }, ...all.filter(item => item.id !== id)]
      if (next.length > 50) forget(new Set([next.pop().id]))
      saveLastPage(storage, path, userID, space, id)
      write(next)
    },
    position(id, offset, anchor) {
      if (!Number.isFinite(offset)) return
      const items = entries()
      const entry = items.find(item => item.id === id)
      if (!entry) return
      entry.offset = Math.max(0, Math.min(1, offset))
      entry.block = anchor?.block
      entry.heading = anchor?.heading
      entry.inset = anchor?.inset
      write(items)
    },
    remove: id => remove(new Set([id])),
    prune(requested, visible) {
      // A concurrent tab may have visited a different page during the lookup.
      const missing = new Set(requested.filter(item => !visible.has(item.id)).map(item => item.id))
      if (missing.size) remove(missing)
    },
  }
}
