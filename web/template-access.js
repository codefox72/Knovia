import { appPath, watchStatus } from './dom.js'

// The space home refresh does not run over documents. Check only the mounted
// dialog, and leave edited values in place when clearing a creation preview.
watchStatus(async () => {
  const modal = document.querySelector('dialog[open].template-manager') || document.querySelector('dialog[open].template-catalog')
  if (!modal) return
  try {
    const response = await fetch(appPath(modal.templateAccessPath), { method: 'HEAD' })
    if (modal.open && [401, 403, 404].includes(response.status)) {
      if (modal.invalidateTemplate) modal.invalidateTemplate()
      else modal.close()
    }
  } catch { /* Retry when the connection recovers. */ }
}, 30000)
