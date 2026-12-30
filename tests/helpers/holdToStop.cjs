const wait = ms => new Promise(r => setTimeout(r, ms))

async function holdToStop(page, durationMs = 3250) {
  const btn = page.getByTestId('hold-stop-btn')
  await btn.waitFor({ state: 'visible', timeout: 5000 })
  const box = await btn.boundingBox()
  if (!box) throw new Error('hold-stop-btn bounding box unavailable')
  const cx = box.x + box.width / 2
  const cy = box.y + box.height / 2
  await page.mouse.move(cx, cy)
  await page.mouse.down()
  await wait(durationMs)
  await page.mouse.up()
}

module.exports = { holdToStop }
