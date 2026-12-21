import { t } from './i18n.js'
import { api, button, element as e, input } from './dom.js'

const path = '/api/search/ask/external'

// Keep permission changes separate from submission. Loading another scope,
// returning to the tab or changing either approval drops the old confirmation.
export function externalDisclosure({ selection, updateSubmit, clear }) {
  const panel = e('div', { class: 'answer-external', 'aria-live': 'polite' })
  const consent = input('externalConsent', { type: 'checkbox', onchange: updateSubmit })
  let pending, disclosure, saving

  function reset() {
    pending?.abort()
    disclosure = ''
    consent.checked = false
    panel.replaceChildren()
    updateSubmit()
  }

  async function change(space, allowed, revision) {
    if (saving) return
    clear()
    reset()
    panel.textContent = t('正在核对资料…')
    saving = api(path, { method: 'PUT', body: { space, allowed, revision } })
    let failed = false
    try {
      await saving
    } catch {
      failed = true
    } finally {
      saving = null
      if (panel.isConnected && failed) noticeChange()
      else if (panel.isConnected) void load()
    }
  }

  function noticeChange() {
    panel.replaceChildren(e('span', { role: 'alert' }, t('暂时无法确认外发设置，请重新核对。')),
      button(t('重新加载'), () => load()))
  }

  async function load() {
    reset()
    if (document.hidden || saving) return
    const { space, directory, includeExpired } = selection()
    const request = pending = new AbortController()
    const query = new URLSearchParams({ space, directory: directory || 0, includeExpired })
    try {
      const data = await api(path + '?' + query, { signal: request.signal })
      if (request.signal.aborted || !panel.isConnected || document.hidden) return
      panel.append(e('strong', {}, t`外部模型 · ${data.name} · ${data.host}`))
      if (space && directory !== null) {
        const folder = data.directoryName ? t`${data.directoryName} 及子页` : t('全部目录')
        panel.append(e('span', {}, data.spaceName, ' › ', folder))
      }
      const controls = e('div', { class: 'answer-permissions' })
      if (data.canManageWorkspace) {
        controls.append(button(data.workspaceAllowed ? t('停止工作区外发') : t('允许工作区外发'),
          () => change(0, !data.workspaceAllowed, data.workspaceRevision)))
      }
      if (data.workspaceAllowed && space && data.canManageSpace) {
        controls.append(button(data.spaceAllowed ? t('停止此空间外发') : t('允许此空间外发'),
          () => change(space, !data.spaceAllowed, data.revision)))
      }
      if (controls.childElementCount) panel.append(controls)
      if (!data.workspaceAllowed) panel.append(t('工作区尚未允许向此模型外发资料。'))
      else if (!space || directory === null) panel.append(t('请先选择一个空间和目录范围。'))
      else if (!data.spaceAllowed) panel.append(t('此空间尚未允许向此模型外发资料。'))
      else if (data.disclosure) {
        disclosure = data.disclosure
        panel.append(e('label', { class: 'check-line' }, consent, t('同意本次外发')))
      }
    } catch {
      if (!request.signal.aborted) noticeChange()
    }
  }

  return {
    panel, load, reset,
    get confirmed() { return consent.checked && disclosure },
    consume() {
      consent.checked = false
      return disclosure
    },
  }
}
