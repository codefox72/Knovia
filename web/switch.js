import { element as e } from './dom.js'
import { t } from './i18n.js'

export const switchState = enabled => enabled ? t('已开启') : t('已关闭')

export function switchTrack() {
  return e('span', { class: 'switch-track', 'aria-hidden': 'true' })
}

export function switchIndicator(state, control = switchTrack()) {
  return e('span', { class: 'switch-indicator' }, e('span', { class: 'switch-state', 'aria-hidden': 'true' }, state), control)
}
