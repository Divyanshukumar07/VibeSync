async function openSubMenu(page) {
  const trigger = page.getByTestId('cc-trigger')
  await trigger.waitFor({ timeout: 5000 })
  const menu = page.getByTestId('cc-menu')
  if (!(await menu.isVisible().catch(() => false))) {
    await trigger.click()
    await menu.waitFor({ state: 'visible', timeout: 4000 })
  }
  return menu
}

async function selectSubOption(page, value) {
  const menu = await openSubMenu(page)
  await menu.locator(`button[data-value="${value}"]`).click()
}

async function getSubOptions(page) {
  const menu = await openSubMenu(page)
  const items = await menu.locator('button[role^="menuitem"]').evaluateAll(els =>
    els.map(el => ({ value: el.dataset.value || '', label: el.textContent.trim(), checked: el.getAttribute('aria-checked') === 'true' }))
  )
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden', timeout: 3000 }).catch(() => {})
  return items
}

async function getSelectedSubValue(page) {
  const menu = await openSubMenu(page)
  const val = await menu.evaluate(el => el.querySelector('button[aria-checked="true"]')?.dataset.value || '')
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden', timeout: 3000 }).catch(() => {})
  return val
}

async function isSubDisabled(page) {
  return page.getByTestId('cc-trigger').isDisabled()
}

module.exports = { openSubMenu, selectSubOption, getSubOptions, getSelectedSubValue, isSubDisabled }
