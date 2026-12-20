export const languages = [['en', 'English'], ['zh-CN', '简体中文'], ['zh-TW', '繁體中文']]
const lang = globalThis.document?.documentElement.lang
export const locale = languages.some(([key]) => key === lang) ? lang : 'en'
const messages = locale === 'en' ? await import('./locales/en.js')
  : locale === 'zh-TW' ? await import('./locales/zh-TW.js') : null
const translations = messages?.default

// Only source literals are keys. Interpolate user content after lookup so it
// cannot be translated or interpreted as part of a message template.
export function t(source, ...values) {
  if (typeof source === 'string') {
    const key = values.length ? source + '|' + values[0] : source
    return translations?.[key] ?? source
  }
  const key = source.reduce((text, part, i) => text + '{' + (i - 1) + '}' + part)
  const one = values[0] === 1 ? messages?.singular?.[key] : undefined
  const message = one ?? translations?.[key] ?? key
  // Keep inline elements in the translated position without parsing user text as HTML.
  if (typeof Node !== 'undefined' && values.some(value => value instanceof Node)) {
    return message.split(/\{(\d+)\}/g).map((part, index) => index % 2 ? values[part] : part)
  }
  return message.replace(/\{(\d+)\}/g, (_, index) => values[index])
}

// The existing menu icon rules match the original, static command labels.
let labels
export function originalLabel(label) {
  if (!translations) return label
  labels ??= new Map(Object.entries(translations).map(([key, value]) => [value, key]))
  return labels.get(label) ?? label
}
