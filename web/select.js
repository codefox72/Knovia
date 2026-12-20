import { t } from './entry-i18n.js'
import { element as e, openFloatingPanel } from './dom.js'
import { icon } from './icons.js'
import './select.css'

let nextID = 0

export function select(name, initialChoices, attributes = {}) {
  const id = `select-options-${++nextID}`
  const value = e('input', { type: 'hidden', name })
  const text = e('span', { class: 'select-value' })
  const trigger = e('button', {
    type: 'button', class: 'select-trigger', role: 'combobox', 'aria-haspopup': 'listbox',
    'aria-expanded': 'false', ...attributes,
  }, text, icon('chevron'))
  const control = e('span', { class: 'custom-select', 'data-select': name }, value, trigger)
  let choices = []
  let options = []
  let active = -1
  let close
  let typeAhead = ''
  let typingTime = 0

  function setValue(next) {
    const picked = choices.find(([key]) => key === String(next))
    value.value = picked?.[0] ?? ''
    text.textContent = picked?.[1] ?? t('无可用选项')
  }

  control.setChoices = (items, selected = items[0]?.[0]) => {
    close?.()
    choices = items.map(([key, label]) => [String(key), label])
    trigger.disabled = choices.length === 0
    value.disabled = choices.length === 0
    setValue(selected)
  }
  Object.defineProperty(control, 'value', { get: () => value.value, set: setValue })
  control.focus = (options) => trigger.focus(options)
  control.setChoices(initialChoices)

  function activate(index) {
    options[active]?.removeAttribute('data-active')
    active = Math.max(0, Math.min(options.length - 1, index))
    const option = options[active]
    option.setAttribute('data-active', '')
    trigger.setAttribute('aria-activedescendant', option.id)
    const viewport = option.parentElement
    if (option.offsetTop < viewport.scrollTop) viewport.scrollTop = option.offsetTop
    else if (option.offsetTop + option.offsetHeight > viewport.scrollTop + viewport.clientHeight) {
      viewport.scrollTop = option.offsetTop + option.offsetHeight - viewport.clientHeight
    }
  }

  function commit(index) {
    const previous = control.value
    setValue(choices[index][0])
    close(true)
    if (control.value === previous) return
    for (const type of ['input', 'change']) control.dispatchEvent(new Event(type, { bubbles: true }))
  }

  function open(anchorIndex) {
    if (trigger.disabled || close) return
    trigger.focus({ preventScroll: true })
    options = choices.map(([key, label], index) => e('div', {
      class: 'select-option', role: 'option', id: `${id}-${index}`,
      'aria-selected': String(key === value.value), 'data-value': key,
      onmousedown: event => event.preventDefault(),
      onclick: () => commit(index),
    }, e('span', {}, label), icon('tick')))
    const panel = e('div', { class: 'select-popup', id, role: 'listbox' }, options)
    const label = trigger.getAttribute('aria-label') || trigger.labels?.[0]?.querySelector('span')?.textContent
    if (label) panel.setAttribute('aria-label', label)
    const bounds = trigger.getBoundingClientRect()
    panel.style.minWidth = `${Math.min(Math.max(bounds.width, 126), innerWidth - 16)}px`
    panel.style.setProperty('--select-room', `${Math.max(bounds.top, innerHeight - bounds.bottom) - 14}px`)
    close = openFloatingPanel(panel, bounds, { trigger, onClose: () => {
      close = undefined
      active = -1
      typeAhead = ''
      trigger.removeAttribute('aria-controls')
      trigger.removeAttribute('aria-activedescendant')
    } })
    trigger.setAttribute('aria-controls', id)
    activate(anchorIndex ?? Math.max(0, choices.findIndex(([key]) => key === value.value)))
  }

  trigger.addEventListener('click', () => {
    if (close) close()
    else open()
  })
  trigger.addEventListener('keydown', event => {
    if (event.isComposing) return
    const { key } = event
    if (key === 'Tab') {
      close?.()
      return
    }
    if (key === 'ArrowDown' || key === 'ArrowUp' || key === 'Home' || key === 'End') {
      event.preventDefault()
      const target = key === 'Home' ? 0 : key === 'End' ? choices.length - 1 : undefined
      if (!close) open(target)
      else activate(target ?? active + (key === 'ArrowUp' ? -1 : 1))
    } else if (close && (key === 'Enter' || key === ' ')) {
      event.preventDefault()
      commit(active)
    } else if (key.length === 1 && key !== ' ' && !event.ctrlKey && !event.altKey && !event.metaKey) {
      event.preventDefault()
      open()
      if (!close) return
      const now = Date.now()
      typeAhead = (now - typingTime < 600 ? typeAhead : '') + key.toLocaleLowerCase()
      typingTime = now
      const search = [...typeAhead].every(char => char === typeAhead[0]) ? typeAhead[0] : typeAhead
      const start = search.length === 1 ? active + 1 : active
      for (let offset = 0; offset < choices.length; offset++) {
        const index = (start + offset) % choices.length
        if (!choices[index][1].toLocaleLowerCase().startsWith(search)) continue
        activate(index)
        break
      }
    }
  })
  trigger.addEventListener('blur', () => close?.())
  return control
}
