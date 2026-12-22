import { element as e, input } from './dom.js'
import { t } from './i18n.js'
import { switchIndicator } from './switch.js'
import './connections.css'

// The card heading shows the saved state. This control describes the pending change.
export function webhookSwitch(label, enabled, hint, disabled = false) {
  const state = e('span', { 'aria-live': 'polite' })
  const control = input('enabled', { type: 'checkbox', role: 'switch', 'aria-label': label, checked: enabled, disabled })
  function refresh() {
    state.textContent = control.checked === Boolean(enabled)
      ? control.checked ? t('已启用') : t('未启用')
      : control.checked ? t('保存后启用') : t('保存后停用')
  }
  control.addEventListener('change', refresh)
  refresh()
  return e('div', { class: 'webhook-switch' },
    e('label', {}, e('strong', {}, label), switchIndicator(state, control)),
    e('small', {}, disabled ? t('请先测试连接，测试通过后才能启用。') : hint))
}
