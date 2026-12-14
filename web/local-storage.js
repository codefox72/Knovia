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

export function saveLastSpace(storage, path, userID, spaceID) {
  saveID(storage, lastSpaceKey(path, userID), spaceID)
}

export function readLastPage(storage, path, userID, spaceID) {
  return readID(storage, lastPageKey(path, userID, spaceID))
}

export function saveLastPage(storage, path, userID, spaceID, pageID) {
  saveID(storage, lastPageKey(path, userID, spaceID), pageID)
}
