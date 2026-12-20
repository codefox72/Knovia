import { appPath, watchStatus } from './dom.js'

// A workspace-wide notification can concern another space. Only a denial
// for this dialog's actual destination or management scope removes its data.
export async function recheckTemplateAccess(modal) {
  if (!modal?.open || !modal.templateAccessPath) return
  try {
    const path = modal.templateAccessPath
    const response = await fetch(appPath(path), { method: 'HEAD' })
    if (modal.open && path === modal.templateAccessPath && [401, 403, 404].includes(response.status)) {
      if (modal.revokeTemplate) modal.revokeTemplate()
      else modal.close()
    }
  } catch { /* Retry when the connection recovers. */ }
}

// An open manager has a separate scope. Its own access check does not
// replace the one for the destination underneath it.
watchStatus(() => Promise.all(Array.from(
  document.querySelectorAll('dialog[open].template-catalog, dialog[open].template-manager'),
  recheckTemplateAccess,
)), 30000)
