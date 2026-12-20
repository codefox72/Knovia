import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { parseSync } from 'vite'

// The full dictionary audit and entry bundles must agree with t() on contexts
// and placeholder positions. Entry calls must be statically enumerable.
export function translationKeys(file, source, strict = false) {
  const { program, errors } = parseSync(file, source)
  if (errors.length) throw new Error(file + ': ' + errors[0].message)
  const keys = new Set()
  function visit(node) {
    if (!node || typeof node !== 'object') return
    if (node.type === 'CallExpression' && node.callee.name === 't') {
      const [key, context] = node.arguments
      const options = key.type === 'ConditionalExpression' ? [key.consequent, key.alternate] : [key]
      for (const option of options) {
        if (option.type === 'Literal') {
          if (context && context.type !== 'Literal') throw new Error(file + ': translation context must be a literal')
          keys.add(option.value + (context ? '|' + context.value : ''))
        } else if (strict) {
          throw new Error(file + ': use literal entry translations in ' + source.slice(node.start, node.end))
        }
      }
    } else if (node.type === 'TaggedTemplateExpression' && node.tag.name === 't') {
      keys.add(node.quasi.quasis.map(q => q.value.cooked).reduce((key, part, i) => key + '{' + (i - 1) + '}' + part))
    }
    for (const child of Object.values(node)) visit(child)
  }
  visit(program)
  const imports = program.body.filter(node => node.type === 'ImportDeclaration').map(node => node.source.value)
  return { keys, imports }
}

// Include the static entry graph and the one lazy screen shown before a
// protected share opens. Follow local JS imports, leaving workspace code lazy.
export function entryTranslations(root, dictionary, watch) {
  const files = new Set([resolve(root, 'start.js'), resolve(root, 'share-password.js')])
  const messages = {}
  const singular = {}
  for (const file of files) {
    watch(file)
    const { keys, imports } = translationKeys(file, readFileSync(file, 'utf8'), true)
    for (const path of imports) {
      if (path.startsWith('.') && path.endsWith('.js')) files.add(resolve(dirname(file), path))
    }
    for (const key of keys) {
      if (!dictionary.default[key]) throw new Error(file + ': missing translation for ' + key)
      messages[key] = dictionary.default[key]
      if (dictionary.singular?.[key]) singular[key] = dictionary.singular[key]
    }
  }
  return 'export default ' + JSON.stringify(messages) + '\nexport const singular = ' + JSON.stringify(singular)
}
