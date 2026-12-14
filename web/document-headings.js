export function documentHeadings(root) {
  return [...root.querySelectorAll('h1,h2,h3,h4,h5,h6')].map(heading => {
    const copy = heading.cloneNode(true)
    copy.querySelectorAll('.ProseMirror-widget,.website-preview-holder,.attachment-download').forEach(widget => widget.remove())
    return { heading, level: Number(heading.tagName[1]), label: copy.textContent.trim() }
  }).filter(item => item.label)
}
