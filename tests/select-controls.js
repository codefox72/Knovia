import assert from 'node:assert/strict'

export async function selectOptions(control) {
  await control.click()
  const id = await control.getAttribute('aria-controls')
  assert.ok(id)
  return control.page().locator(`#${id}`)
}

export async function chooseOption(control, value) {
  const options = await selectOptions(control)
  await options.locator(`[role="option"][data-value=${JSON.stringify(String(value))}]`).click()
  await options.waitFor({ state: 'detached' })
}
