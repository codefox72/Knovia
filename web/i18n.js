import { loadFullLanguage } from './entry-i18n.js'

// Many workspace and reader modules translate option lists during evaluation.
// Gate their imports even when the HTML had no workspace download hint.
await loadFullLanguage()
export { languages, locale, originalLabel, t } from './entry-i18n.js'
