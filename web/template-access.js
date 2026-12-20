import { appPath, watchStatus } from './dom.js'

// A workspace-wide notification can concern another space. Only a denial
// for this dialog's actual destination or management scope removes its data.
export async function recheckTemplateAccess(modal) {
  if (!modal?.open || !modal.templateAccessPath) return
  try {
    const response = await fetch(appPath(modal.templateAccessPath), { method: 'HEAD' })
    if (modal.open && [401, 403, 404].includes(response.status)) {
      if (modal.revokeTemplate) modal.revokeTemplate()
      else modal.close()
    }
  } catch { /* Retry when the connection recovers. */ }
}

watchStatus(() => recheckTemplateAccess(document.querySelector('dialog[open].template-manager') ||
  document.querySelector('dialog[open].template-catalog')), 30000)
