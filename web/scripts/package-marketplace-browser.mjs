// Real-browser draft checks against an already running isolated gateway.
// Required: PACKAGE_UI_BASE_URL, PACKAGE_UI_CREDENTIALS_FILE (0600 JSON with
// seller:{username,password}, buyer:{username,password}), PLAYWRIGHT_MODULE.
// No API mocks or persisted credentials/sessions. Set PACKAGE_UI_PUBLISH=1
// only with PACKAGE_UI_CHANNEL_ID pointing to a public HTTPS mock upstream;
// this optional probe must never use a paid provider credential.
import assert from 'node:assert/strict'
import { mkdir, readFile, stat } from 'node:fs/promises'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

const base = process.env.PACKAGE_UI_BASE_URL
const credentialsFile = process.env.PACKAGE_UI_CREDENTIALS_FILE
assert(
  base && credentialsFile,
  'Set PACKAGE_UI_BASE_URL and PACKAGE_UI_CREDENTIALS_FILE'
)
const target = new URL(base)
assert(
  ['127.0.0.1', 'localhost'].includes(target.hostname),
  'Use an isolated loopback gateway, never a production account'
)
assert(
  ((await stat(credentialsFile)).mode & 0o077) === 0,
  'Credential file must not be accessible to group/others'
)
const accounts = JSON.parse(await readFile(credentialsFile, 'utf8'))
const modulePath = process.env.PLAYWRIGHT_MODULE || 'playwright'
const playwright = await import(
  modulePath.startsWith('/') ? pathToFileURL(modulePath).href : modulePath
)
const browser = await playwright.chromium.launch({
  channel: process.env.PACKAGE_UI_BROWSER || 'chrome',
  headless: true,
})
const context = await browser.newContext({
  locale: 'en-US',
  viewport: { width: 1440, height: 1000 },
})
const page = await context.newPage()
const failures = []
page.on('pageerror', (error) => failures.push(error.message))
const outcomes = []

async function signIn(account) {
  await page.goto(`${base}/sign-in`)
  await page
    .getByLabel('Username or Email', { exact: true })
    .fill(account.username)
  await page.getByLabel('Password', { exact: true }).fill(account.password)
  const legal = page.getByRole('checkbox')
  if (await legal.count()) await legal.first().check()
  await page.getByRole('button', { name: /^(Sign in|Login)$/i }).click()
  await page.waitForURL((url) => !url.pathname.includes('sign-in'))
}
async function chooseMany(id, value) {
  const input = page.locator(`#${id}`)
  await input.fill(value)
  const options = page.getByRole('option')
  await options.first().waitFor()
  // Combobox accessible names normalize underscores to spaces.
  const option = page.getByRole('option', {
    name: new RegExp(`^${value.replaceAll('_', '[ _]')}$`, 'i'),
  })
  await option.click()
  await page.getByLabel('Title', { exact: true }).click()
}

try {
  await signIn(accounts.seller)
  await page.goto(`${base}/subscriptions`)
  await page.getByRole('button', { name: 'Create Plan', exact: true }).waitFor()
  await page.getByRole('button', { name: 'Create Plan', exact: true }).click()
  const title = `Browser draft ${Date.now()}`
  await page.getByLabel('Title', { exact: true }).fill(title)
  const channels = page.locator('#plan-channel option')
  const channelValue =
    process.env.PACKAGE_UI_CHANNEL_ID ||
    (await channels.nth(1).getAttribute('value'))
  assert(channelValue, 'Seed one seller-owned channel')
  await page.locator('#plan-channel').selectOption(channelValue)
  await chooseMany('plan-models', process.env.PACKAGE_UI_MODEL || 'gpt-4o')
  await chooseMany(
    'plan-endpoints',
    process.env.PACKAGE_UI_ENDPOINT || 'chat_completions'
  )
  const saved = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === '/api/user/plans' &&
      response.request().method() === 'POST'
  )
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  const saveResponse = await saved
  const result = await saveResponse.json()
  if (!result.success) {
    console.log(
      JSON.stringify({ draftRequest: saveResponse.request().postDataJSON() })
    )
  }
  assert.equal(
    result.success,
    true,
    `Real backend must persist the draft: ${result.message ?? result.code ?? 'unknown error'}`
  )
  assert.equal(result.data.title, title)
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  await page.getByText(title, { exact: true }).first().waitFor()
  outcomes.push('desktop: real backend quota draft save')

  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: 'Create Plan', exact: true }).focus()
  await page.keyboard.press('Enter')
  await page.getByRole('dialog').waitFor()
  await page.locator('#plan-mode').selectOption('tokens')
  assert.equal(
    await page.locator('#plan-custom_seconds').count(),
    0,
    'Token packages must not request expiry seconds'
  )
  await page.getByLabel('Total tokens', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'hidden' })
  outcomes.push('mobile: keyboard open/close and token-specific fields')

  await page.goto(`${base}/model-pricing/user`)
  await page.getByRole('heading', { name: 'My model pricing' }).waitFor()
  const modelChoice = page.getByRole('combobox', {
    name: 'Model pricing',
    exact: true,
  })
  await modelChoice.waitFor()
  await modelChoice.click()
  await page
    .getByRole('option', { name: /gpt-4o/ })
    .first()
    .click()
  outcomes.push('seller personal pricing route and scoped model load')

  await page.getByRole('combobox', { name: 'Editor mode', exact: true }).click()
  await page
    .getByRole('option', { name: 'Expression editor', exact: true })
    .click()
  await page
    .getByLabel('Billing expression', { exact: true })
    .fill('tier("base", p * 1 + c * 2)')
  const pricingSave = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === '/api/user/model_pricing' &&
      response.request().method() === 'PATCH'
  )
  await page
    .getByRole('button', { name: 'Save model prices', exact: true })
    .click()
  assert.equal(
    (await (await pricingSave).json()).success,
    true,
    'Save real personal pricing'
  )
  outcomes.push('real personal pricing save')
  if (process.env.PACKAGE_UI_PUBLISH === '1') {
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto(`${base}/subscriptions`)
    const row = page.getByRole('row').filter({ hasText: title }).first()
    await row.getByRole('button', { name: 'Publish', exact: true }).click()
    const published = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname ===
        `/api/user/plans/${result.data.id}/publish`
    )
    await page.getByRole('button', { name: 'Confirm', exact: true }).click()
    const publishedResult = await (await published).json()
    assert.equal(
      publishedResult.success,
      true,
      `Publish probe: ${publishedResult.message ?? ''}`
    )
    outcomes.push(
      'public HTTPS mock: seller explicitly publishes plan through UI'
    )
  }

  // Sign out through the application so its actual authenticated cache cleanup
  // runs; do not clear storage or forge a new session for the account switch.
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page
    .locator('button[data-slot="dropdown-menu-trigger"]')
    .filter({ has: page.locator('[data-slot="avatar"]') })
    .click()
  await page.getByRole('menuitem', { name: 'Sign out', exact: true }).click()
  await page.getByRole('button', { name: 'Sign out', exact: true }).click()
  await page.waitForURL((url) => url.pathname.includes('sign-in'))
  await signIn(accounts.buyer)
  await page.goto(`${base}/subscriptions`)
  await page.getByRole('heading', { name: 'Package management' }).waitFor()
  assert.equal(
    await page.getByText(title, { exact: true }).count(),
    0,
    'Other account must not see seller private plans'
  )
  await page.goto(`${base}/entitlements`)
  await page.getByRole('heading', { name: 'Purchased entitlements' }).waitFor()
  outcomes.push('buyer account isolation and unified entitlements route')
  if (process.env.PACKAGE_UI_PURCHASE === '1') {
    assert.equal(
      process.env.PACKAGE_UI_PUBLISH,
      '1',
      'Purchase must use the plan explicitly published in this run'
    )
    await page.goto(`${base}/marketplace/plans/${result.data.id}`)
    await page.getByRole('button', { name: 'Purchase', exact: true }).click()
    const confirm = page.getByRole('button', {
      name: 'Confirm purchase',
      exact: true,
    })
    const consent = page.getByRole('checkbox', {
      name: 'I understand the custom upstream risks',
      exact: true,
    })
    await consent.waitFor()
    assert.equal(
      await confirm.isDisabled(),
      true,
      'Custom risk confirmation must be disabled before consent'
    )
    if (process.env.PACKAGE_UI_SCREENSHOT_DIR) {
      await mkdir(process.env.PACKAGE_UI_SCREENSHOT_DIR, { recursive: true })
      await page.getByRole('alertdialog').screenshot({
        path: join(
          process.env.PACKAGE_UI_SCREENSHOT_DIR,
          'purchase-consent.png'
        ),
      })
    }
    await consent.focus()
    await page.keyboard.press('Space')
    const purchase = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname ===
          '/api/user/marketplace/purchases' &&
        response.request().method() === 'POST'
    )
    await confirm.click()
    const purchased = await (await purchase).json()
    assert.equal(
      purchased.success,
      true,
      `Purchase: ${purchased.message ?? ''}`
    )
    assert.equal(
      purchased.data.token_id > 0,
      true,
      'Purchase returns token access metadata, never the plaintext key'
    )
    assert.equal(
      Boolean(purchased.data.token_key_masked),
      true,
      'Purchase must include masked token metadata for its on-demand copy control'
    )
    assert.equal(
      Object.hasOwn(purchased.data, 'key'),
      false,
      'Purchase response must not contain plaintext key material'
    )
    assert.equal(
      Object.hasOwn(purchased.data, 'token_key'),
      false,
      'Purchase response must not contain plaintext token key material'
    )
    await page
      .getByRole('heading', { name: 'Purchase completed', exact: true })
      .waitFor()
    await page.getByRole('button', { name: 'Copy Key', exact: true }).waitFor()
    if (process.env.PACKAGE_UI_SCREENSHOT_DIR) {
      await page.getByRole('alertdialog').screenshot({
        path: join(
          process.env.PACKAGE_UI_SCREENSHOT_DIR,
          'purchase-completed.png'
        ),
        mask: [page.getByRole('alertdialog').locator('.font-mono')],
      })
    }
    await page.getByRole('button', { name: 'Done', exact: true }).click()
    await page.goto(`${base}/entitlements`)
    await page.getByText(title, { exact: true }).first().waitFor()
    const entitlement = page.getByRole('row').filter({ hasText: title }).first()
    await entitlement
      .getByRole('button', { name: 'Copy Key', exact: true })
      .waitFor()
    outcomes.push(
      'public HTTPS mock: real buyer quote, keyboard risk consent, purchase success and entitlement token access control'
    )
  }
  assert.deepEqual(failures, [], 'No browser runtime errors')
  console.log(
    JSON.stringify(
      {
        status: 'passed',
        outcomes,
        notVerified: [
          'paid provider calls',
          'purchase and settlement against real upstream',
        ],
      },
      null,
      2
    )
  )
} catch (error) {
  console.error(
    JSON.stringify({
      status: 'failed',
      completed: outcomes,
      url: new URL(page.url()).pathname,
      message: error.message,
    })
  )
  throw error
} finally {
  await context.close()
  await browser.close()
}
