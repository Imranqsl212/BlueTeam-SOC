// Playwright's page timeout starts after newPage() returns. The browser
// transport and fresh context can stall before there is a page to configure.
const steps = new Set([
  'new-context',
  'new-page',
  'route',
  'init-script',
  'close-page',
  'close-context',
  'close-browser',
])
export async function browserStep(stage, operation, limit = 15000) {
  if (!steps.has(stage)) throw new Error('Unknown browser step')
  let timer
  try {
    return await Promise.race([
      operation(),
      new Promise((_, reject) => {
        timer = setTimeout(() => {
          const err = new Error('Timed out during ' + stage)
          err.name = 'TimeoutError'
          err.browserStep = stage
          reject(err)
        }, limit)
      }),
    ])
  } finally {
    clearTimeout(timer)
  }
}
// A transport outage can also delay cleanup. Preserve the first failing
// operation and still wait for the owner's close attempt.
export async function usingBrowserResource(run, stage, close) {
  let failed = false
  try {
    return await run()
  } catch (err) {
    failed = true
    throw err
  } finally {
    try {
      await browserStep(stage, close)
    } catch (err) {
      if (!failed) throw err
    }
  }
}

// Keep the same transport deadlines before, during and after a visit. No
// site operation or browser context is retried when the transport stops.
export async function withBrowserContext(browser, options, visit) {
  const context = await browserStep('new-context', () => browser.newContext(options))
  return usingBrowserResource(
    () => visit(context),
    'close-context',
    () => context.close(),
  )
}
