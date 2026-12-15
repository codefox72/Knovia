import english, { singular } from './locales/en.js'
import traditional from './locales/zh-TW.js'

export const languages = [['en', 'English'], ['zh-CN', '简体中文'], ['zh-TW', '繁體中文']]
const lang = globalThis.document?.documentElement.lang
export const locale = languages.some(([key]) => key === lang) ? lang : 'en'
const translations = { en: english, 'zh-TW': traditional }[locale]

// Only source literals are keys. Interpolate user content after lookup so it
// cannot be translated or interpreted as part of a message template.
export function t(source, ...values) {
  if (typeof source === 'string') {
    const key = values.length ? source + '|' + values[0] : source
    return translations?.[key] ?? source
  }
  if (!translations) return String.raw({ raw: source }, ...values)
  const key = source.reduce((text, part, i) => text + '{' + (i - 1) + '}' + part)
  const one = locale === 'en' && values[0] === 1 ? singular[key] : undefined
  return (one ?? translations[key] ?? key).replace(/\{(\d+)\}/g, (_, index) => values[index])
}

// The existing menu icon rules match the original, static command labels.
let labels
export function originalLabel(label) {
  if (!translations) return label
  labels ??= new Map(Object.entries(translations).map(([key, value]) => [value, key]))
  return labels.get(label) ?? label
}
