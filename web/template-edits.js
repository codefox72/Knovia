// Keep provenance at the same offsets as the current text. Deleting or
// replacing a range removes its previous contents, including unsaved edits.
export function templateEdits(value) {
  let added = new Uint8Array(value.length)
  return {
    get text() { return value },
    retained() {
      let kept = ''
      for (let i = 0; i < value.length; i++) if (added[i]) kept += value[i]
      return kept
    },
    update(next, selection, inserted = true) {
      if (next === value) return
      let start = 0
      let end = 0
      // A selected replacement can share a suffix with the old field.
      // Retain it when the editor confirms that range was overwritten.
      if (selection && !next.includes(value) && !value.includes(next) &&
          next.startsWith(value.slice(0, selection.from)) && next.endsWith(value.slice(selection.to)) &&
          selection.from + value.length - selection.to <= next.length) {
        start = selection.from
        end = value.length - selection.to
      } else {
        const limit = Math.min(value.length, next.length)
        while (start < limit && value[start] === next[start]) start++
        while (end < limit - start && value[value.length - 1 - end] === next[next.length - 1 - end]) end++
      }
      const mask = new Uint8Array(next.length)
      mask.set(added.subarray(0, start))
      mask.set(added.subarray(value.length - end), next.length - end)
      if (inserted) mask.fill(1, start, next.length - end)
      added = mask
      value = next
    },
  }
}

// Delegate to include fields added while the manager is open. Use the
// browser's final value for paste, composition and replacement operations.
export function watchTemplateInputs(root) {
  let selection
  root.addEventListener('beforeinput', ({ target }) => {
    selection = target.selectionStart == null ? null : { target, from: target.selectionStart, to: target.selectionEnd }
  })
  root.addEventListener('input', ({ target, inputType }) => {
    if (!target.matches('textarea, input:not([type=checkbox])')) return
    target.templateEdits ??= templateEdits(target.defaultValue)
    const restored = inputType === 'historyUndo' || inputType === 'historyRedo'
    target.templateEdits.update(target.value, selection?.target === target ? selection : null, !restored)
    selection = null
  }, true)
}
