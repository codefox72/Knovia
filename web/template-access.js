import { appPath, watchStatus } from './dom.js'

// A workspace-wide notification can concern another space. Only a denial
// for this dialog's actual destination or management scope removes its data.
export function recheckTemplateAccess(modal) {
  if (!modal?.open || !modal.templateAccessPath) return
  const path = modal.templateAccessPath
  const refresh = modal.refreshTemplate
  const check = fetch(appPath(path), { method: 'HEAD' }).then(response => {
    if (!modal.open || modal.templateCheck !== check || path !== modal.templateAccessPath) return
    if ([401, 403, 404].includes(response.status)) {
      if (modal.revokeTemplate) modal.revokeTemplate()
      else modal.close()
    } else if (response.ok && refresh === modal.refreshTemplate) {
      // Authorization for the destination does not cover individual sources.
      if (refresh) return refresh()
    }
    return response.ok
  }).catch(() => false)
  modal.templateCheck = check
  return check
}

// A stalled access check must never hold up a committed receipt. If the
// result is uncertain, show success in place and skip navigation.
export async function templateNavigationAllowed(modal) {
  if (!modal.templateCheck) return true
  let timer
  const deadline = new Promise(resolve => { timer = setTimeout(() => resolve(false), 650) })
  try {
    let checked
    do {
      checked = modal.templateCheck
      if (!await Promise.race([checked, deadline])) return false
    } while (checked !== modal.templateCheck)
    return true
  } finally {
    clearTimeout(timer)
  }
}

// An open manager has a separate scope. Its own access check does not
// replace the one for the destination underneath it.
watchStatus(() => Promise.all(Array.from(
  document.querySelectorAll('dialog[open].template-catalog, dialog[open].template-manager'),
  recheckTemplateAccess,
)), 30000)
