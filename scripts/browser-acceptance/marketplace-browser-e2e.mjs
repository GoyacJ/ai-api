// Full marketplace browser acceptance (remediation plan S6).
//
// Environment setup may create two ordinary users, fund the buyer, enable the
// marketplace and provide a real provider key. It must leave both users without
// marketplace channels, listings or orders. Every channel, owned API key,
// listing and purchase below is created through the corresponding console UI.
// Relay calls use only keys copied by those UI flows.
//
// Required environment:
//   GATEWAY_URL
//   MARKETPLACE_E2E_SELLER_USERNAME / MARKETPLACE_E2E_SELLER_PASSWORD
//   MARKETPLACE_E2E_BUYER_USERNAME / MARKETPLACE_E2E_BUYER_PASSWORD
//   MARKETPLACE_E2E_UPSTREAM_API_KEY (real public provider credential)
// Optional:
//   BROWSER_BIN (defaults to the standard macOS Chrome path)
//   MARKETPLACE_E2E_MODEL (defaults to gpt-4o)
//   MARKETPLACE_BROWSER_EVIDENCE_PATH (sanitized JSON result file)
//
// No secret values are printed or written to the evidence file.

import { spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const REPO_ROOT = join(dirname(fileURLToPath(import.meta.url)), '../..')
const ACCEPTANCE_LOCALES = ['en', 'zh', 'zh-TW', 'fr', 'ja', 'ru', 'vi']

const CHROME =
  process.env.BROWSER_BIN ||
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const BASE = process.env.GATEWAY_URL?.replace(/\/+$/, '')
const SELLER = {
  username: process.env.MARKETPLACE_E2E_SELLER_USERNAME,
  password: process.env.MARKETPLACE_E2E_SELLER_PASSWORD,
}
const BUYER = {
  username: process.env.MARKETPLACE_E2E_BUYER_USERNAME,
  password: process.env.MARKETPLACE_E2E_BUYER_PASSWORD,
}
const PROVIDER_KEY = process.env.MARKETPLACE_E2E_UPSTREAM_API_KEY
const MODEL = process.env.MARKETPLACE_E2E_MODEL || 'gpt-4o'
const results = []
const orderEvidence = []
const evidenceContext = {}
const ok = (message) => {
  results.push({ status: 'PASS', message })
  console.log(`  PASS ${message}`)
}
const bad = (message) => {
  results.push({ status: 'FAIL', message })
  console.log(`  FAIL ${message}`)
}

let profile
let chrome
let cdp
let sellerPage
let buyerPage
let notRun = false
const pageErrors = new Map()

function check(condition, message) {
  if (!condition) {
    bad(message)
    throw new Error('acceptance assertion failed')
  }
  ok(message)
}

const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function endpoint() {
  const portFile = join(profile, 'DevToolsActivePort')
  for (let attempt = 0; attempt < 100; attempt++) {
    try {
      const [port] = readFileSync(portFile, 'utf8').split('\n')
      const response = await fetch(`http://127.0.0.1:${port}/json/version`)
      if (response.ok) return (await response.json()).webSocketDebuggerUrl
    } catch {}
    await delay(200)
  }
  throw new Error('browser devtools endpoint unavailable')
}

class CDP {
  constructor(ws) {
    this.ws = ws
    this.id = 0
    this.pending = new Map()
    this.listeners = new Map()
  }

  static async connect(url) {
    const ws = new WebSocket(url)
    await new Promise((resolve, reject) => {
      ws.onopen = resolve
      ws.onerror = reject
    })
    const client = new CDP(ws)
    ws.onmessage = (event) => {
      const message = JSON.parse(event.data)
      if (message.id && client.pending.has(message.id)) {
        const { resolve, reject, timer } = client.pending.get(message.id)
        clearTimeout(timer)
        client.pending.delete(message.id)
        message.error
          ? reject(new Error('CDP command failed'))
          : resolve(message.result)
        return
      }
      for (const listener of client.listeners.get(message.method) ?? []) {
        listener(message)
      }
    }
    return client
  }

  on(method, listener) {
    const listeners = this.listeners.get(method) ?? []
    listeners.push(listener)
    this.listeners.set(method, listeners)
  }

  send(method, params = {}, sessionId) {
    const id = ++this.id
    this.ws.send(
      JSON.stringify({
        id,
        method,
        params,
        ...(sessionId ? { sessionId } : {}),
      })
    )
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        if (!this.pending.has(id)) return
        this.pending.delete(id)
        reject(new Error('CDP command timed out'))
      }, 30000)
      this.pending.set(id, { resolve, reject, timer })
    })
  }
}

async function createPage() {
  const { browserContextId } = await cdp.send('Target.createBrowserContext', {
    disposeOnDetach: true,
  })
  const { targetId } = await cdp.send('Target.createTarget', {
    url: 'about:blank',
    browserContextId,
  })
  const { sessionId } = await cdp.send('Target.attachToTarget', {
    targetId,
    flatten: true,
  })
  await cdp.send('Page.enable', {}, sessionId)
  await cdp.send('Runtime.enable', {}, sessionId)
  await cdp.send('Network.enable', {}, sessionId)
  await cdp.send('Log.enable', {}, sessionId)
  await cdp.send('Emulation.setLocaleOverride', { locale: 'en-US' }, sessionId)
  await cdp.send(
    'Page.addScriptToEvaluateOnNewDocument',
    {
      source: `(() => {
      window.__marketplacePageErrors = []
      window.__marketplaceClipboard = ''
      addEventListener('error', () => window.__marketplacePageErrors.push('error'))
      addEventListener('unhandledrejection', () => window.__marketplacePageErrors.push('rejection'))
      try {
        Object.defineProperty(navigator, 'clipboard', {
          configurable: true,
          value: { writeText: async (text) => { window.__marketplaceClipboard = String(text) } },
        })
      } catch {}
      const execCommand = document.execCommand.bind(document)
      document.execCommand = (command, ...args) => {
        if (command === 'copy') {
          const active = document.activeElement
          window.__marketplaceClipboard = String(active?.value ?? getSelection()?.toString() ?? '')
          return true
        }
        return execCommand(command, ...args)
      }
    })()`,
    },
    sessionId
  )
  pageErrors.set(sessionId, 0)
  cdp.on('Runtime.exceptionThrown', (event) => {
    if (event.sessionId === sessionId)
      pageErrors.set(sessionId, pageErrors.get(sessionId) + 1)
  })
  cdp.on('Log.entryAdded', (event) => {
    if (event.sessionId === sessionId && event.params.entry.level === 'error') {
      pageErrors.set(sessionId, pageErrors.get(sessionId) + 1)
    }
  })
  return { browserContextId, targetId, sessionId }
}

async function evaluate(page, expression) {
  const response = await cdp.send(
    'Runtime.evaluate',
    {
      expression,
      awaitPromise: true,
      returnByValue: true,
    },
    page.sessionId
  )
  if (response.exceptionDetails) throw new Error('page interaction failed')
  return response.result.value
}

async function waitFor(page, expression, label, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      if (await evaluate(page, expression)) return true
    } catch {}
    await delay(250)
  }
  bad(`${label} (timed out)`)
  return false
}

async function goto(page, path) {
  await cdp.send('Page.navigate', { url: `${BASE}${path}` }, page.sessionId)
  return waitFor(
    page,
    "document.readyState === 'complete'",
    `page loaded: ${path}`
  )
}

async function clickAt(page, point) {
  if (!point) return false
  await cdp.send('Target.activateTarget', { targetId: page.targetId })
  await cdp.send(
    'Input.dispatchMouseEvent',
    { type: 'mouseMoved', x: point.x, y: point.y },
    page.sessionId
  )
  await cdp.send(
    'Input.dispatchMouseEvent',
    { type: 'mousePressed', x: point.x, y: point.y, button: 'left', clickCount: 1 },
    page.sessionId
  )
  await cdp.send(
    'Input.dispatchMouseEvent',
    { type: 'mouseReleased', x: point.x, y: point.y, button: 'left', clickCount: 1 },
    page.sessionId
  )
  return true
}

async function dispatchKey(page, key, code, windowsVirtualKeyCode, modifiers = 0) {
  await cdp.send(
    'Input.dispatchKeyEvent',
    { type: 'rawKeyDown', key, code, windowsVirtualKeyCode, modifiers },
    page.sessionId
  )
  await cdp.send(
    'Input.dispatchKeyEvent',
    { type: 'keyUp', key, code, windowsVirtualKeyCode, modifiers },
    page.sessionId
  )
}

async function typeInto(page, targetExpression, value, submit = false) {
  const point = await evaluate(
    page,
    `(() => {
    const target = ${targetExpression}
    if (!target || !target.getClientRects().length || target.disabled) return null
    target.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = target.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(page, point))) throw new Error('text field unavailable')

  const prepared = await evaluate(
    page,
    `(() => {
    const target = ${targetExpression}
    if (!target || document.activeElement !== target || target.readOnly) return false
    if (target instanceof HTMLInputElement && target.type === 'number') {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(target, '')
      target.dispatchEvent(new Event('input', { bubbles: true }))
    } else if (typeof target.select === 'function') {
      target.select()
    }
    return true
  })()`
  )
  if (!prepared) throw new Error('text field did not receive browser focus')

  await cdp.send('Input.insertText', { text: value }, page.sessionId)
  if (submit) await dispatchKey(page, 'Enter', 'Enter', 13)
}

async function clickButton(page, name, index = -1) {
  const point = await evaluate(
    page,
    `(() => {
    const visible = (element) => !!(element.getClientRects().length)
    const matches = [...document.querySelectorAll('button,[role="button"]')]
      .filter((element) => visible(element) &&
        (element.getAttribute('aria-label')?.trim() === ${JSON.stringify(name)} ||
         element.innerText.trim() === ${JSON.stringify(name)}))
    const target = matches[${index < 0 ? 'matches.length - 1' : index}]
    if (!target) return null
    target.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = target.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(page, point))) throw new Error(`button unavailable: ${name}`)
}

async function clickText(page, text) {
  const point = await evaluate(
    page,
    `(() => {
    const visible = (element) => !!(element.getClientRects().length)
    const matches = [...document.querySelectorAll('[role="option"],[role="menuitem"],a,button')]
      .filter((element) => visible(element) && element.innerText.trim() === ${JSON.stringify(text)})
    if (!matches.length) return false
    const target = matches[matches.length - 1]
    target.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = target.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(page, point))) throw new Error(`option unavailable: ${text}`)
}

async function fillByLabel(page, labelText, value, index = 0) {
  const targetExpression = `(() => {
    const labels = [...document.querySelectorAll('label')]
      .filter((label) => label.innerText.trim().startsWith(${JSON.stringify(labelText)}))
    const label = labels[${index}]
    if (!label) return false
    const input = label.control || document.getElementById(label.htmlFor)
    return input && 'value' in input ? input : null
  })()`
  await typeInto(page, targetExpression, value)
}

async function fillByPlaceholder(page, placeholder, value) {
  const targetExpression = `(() => {
    const input = [...document.querySelectorAll('input,textarea')]
      .find((element) => element.placeholder === ${JSON.stringify(placeholder)} && element.getClientRects().length)
    return input || null
  })()`
  await typeInto(page, targetExpression, value, true)
}

async function selectByLabel(page, labelText, optionText, index = 0) {
  const point = await evaluate(
    page,
    `(() => {
    const labels = [...document.querySelectorAll('label')]
      .filter((label) => label.innerText.trim().startsWith(${JSON.stringify(labelText)}))
    const label = labels[${index}]
    if (!label) return false
    let parent = label
    for (let depth = 0; parent && depth < 6; depth++, parent = parent.parentElement) {
      const trigger = parent.querySelector('button[role="combobox"]')
      if (trigger && trigger.getClientRects().length) {
        trigger.scrollIntoView({ block: 'center', inline: 'center' })
        const rect = trigger.getBoundingClientRect()
        return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
      }
    }
    return null
  })()`
  )
  if (!(await clickAt(page, point))) throw new Error(`select unavailable: ${labelText}`)
  await clickText(page, optionText)
}

async function selectFirstOption(page, labelText) {
  const point = await evaluate(
    page,
    `(() => {
    const label = [...document.querySelectorAll('label')]
      .find((item) => item.innerText.trim().startsWith(${JSON.stringify(labelText)}))
    if (!label) return false
    let parent = label
    for (let depth = 0; parent && depth < 6; depth++, parent = parent.parentElement) {
      const trigger = parent.querySelector('button[role="combobox"]')
      if (trigger && trigger.getClientRects().length) {
        trigger.scrollIntoView({ block: 'center', inline: 'center' })
        const rect = trigger.getBoundingClientRect()
        return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
      }
    }
    return null
  })()`
  )
  if (!(await clickAt(page, point))) throw new Error(`select unavailable: ${labelText}`)
  const optionPoint = await evaluate(
    page,
    `(() => {
    const option = [...document.querySelectorAll('[role="option"]')]
      .find((item) => item.getClientRects().length && !item.getAttribute('aria-disabled'))
    if (!option) return null
    option.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = option.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(page, optionPoint))) throw new Error(`select option unavailable: ${labelText}`)
}

async function clickRowAction(page, rowText, action) {
  const point = await evaluate(
    page,
    `(() => {
    const row = [...document.querySelectorAll('tr,[role="row"]')]
      .find((item) => item.innerText.includes(${JSON.stringify(rowText)}))
    if (!row) return false
    const button = [...row.querySelectorAll('button,[role="button"]')]
      .find((item) => item.getAttribute('aria-label') === ${JSON.stringify(action)} ||
        item.innerText.trim() === ${JSON.stringify(action)})
    if (!button) return null
    button.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = button.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(page, point))) throw new Error(`row action unavailable: ${action}`)
}

async function captureLoginToken(page, username, password) {
  let token
  cdp.on('Network.responseReceived', async (event) => {
    if (
      event.sessionId !== page.sessionId ||
      !event.params.response.url.endsWith('/api/user/login')
    )
      return
    try {
      const response = await cdp.send(
        'Network.getResponseBody',
        {
          requestId: event.params.requestId,
        },
        page.sessionId
      )
      const json = JSON.parse(response.body)
      token = json.success === true ? json.data?.access_token : undefined
    } catch {}
  })

  await goto(page, '/sign-in')
  const formReady = await waitFor(
    page,
    "[...document.querySelectorAll('input')].filter((input) => input.type !== 'hidden').length >= 2",
    'login form is ready'
  )
  if (!formReady) return null
  const usernameInput = `(() => {
    const inputs = [...document.querySelectorAll('input')]
      .filter((input) => input.type !== 'hidden' && !input.disabled)
    return inputs[0] || null
  })()`
  const passwordInput = `(() => {
    const inputs = [...document.querySelectorAll('input')]
      .filter((input) => input.type !== 'hidden' && !input.disabled)
    return inputs[1] || null
  })()`
  await typeInto(page, usernameInput, username)
  await typeInto(page, passwordInput, password, true)
  const homeReady = await waitFor(
    page,
    "!location.pathname.includes('sign-in') && document.body.innerText.includes('My Channels')",
    'authenticated console page rendered'
  )
  if (!homeReady) return null
  const tokenReady = await waitForValue(
    () => token,
    'authenticated browser session token'
  )
  return tokenReady ? token : null
}

async function waitForValue(readValue, label, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const value = readValue()
    if (value) return value
    await delay(100)
  }
  bad(`${label} (timed out)`)
  return null
}

function waitForNetworkResponse(page, matches, timeoutMs = 30000) {
  return new Promise((resolve, reject) => {
    let settled = false
    const timer = setTimeout(() => {
      settled = true
      reject(new Error('expected browser request did not complete'))
    }, timeoutMs)
    cdp.on('Network.responseReceived', (event) => {
      if (
        settled ||
        event.sessionId !== page.sessionId ||
        !matches(event.params.response.url)
      )
        return
      settled = true
      clearTimeout(timer)
      resolve({
        requestId: event.params.requestId,
        status: event.params.response.status,
      })
    })
  })
}

async function callApi(token, path, method = 'GET', body) {
  const response = await fetch(`${BASE}${path}`, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  })
  let json
  try {
    json = await response.json()
  } catch {
    throw new Error(`API response invalid: ${path}`)
  }
  return { status: response.status, json }
}

async function api(token, path, method = 'GET', body) {
  const { status, json } = await callApi(token, path, method, body)
  if (status < 200 || status >= 300 || json.success === false) {
    throw new Error(
      `API request failed: ${method} ${path} (${status})`
    )
  }
  return json.data
}

function items(payload) {
  if (Array.isArray(payload)) return payload
  if (Array.isArray(payload?.items)) return payload.items
  return []
}

function translated(locale, key) {
  const path = join(REPO_ROOT, 'web/src/i18n/locales', `${locale}.json`)
  const catalog = JSON.parse(readFileSync(path, 'utf8'))
  return catalog.translation?.[key]
}

async function verifyMobileListing(page, listing) {
  await cdp.send(
    'Emulation.setDeviceMetricsOverride',
    { width: 390, height: 844, deviceScaleFactor: 1, mobile: true },
    page.sessionId
  )
  try {
    await goto(page, `/marketplace/listings/${listing.id}`)
    const purchaseReady = await waitFor(
      page,
      "[...document.querySelectorAll('button')].some((button) => button.innerText.trim() === 'Purchase')",
      'mobile listing purchase action rendered'
    )
    if (!purchaseReady) throw new Error('mobile listing purchase action unavailable')
    const details = await evaluate(
      page,
      `(() => {
      const purchase = [...document.querySelectorAll('button')]
        .find((button) => button.innerText.trim() === 'Purchase')
      if (!purchase) return null
      const rect = purchase.getBoundingClientRect()
      return {
        viewport: document.documentElement.clientWidth,
        page: document.documentElement.scrollWidth,
        buttonVisible: rect.width > 0 && rect.height > 0,
        buttonInViewport: rect.left >= 0 && rect.right <= innerWidth,
      }
    })()`
    )
    check(
      Boolean(details && details.page <= details.viewport + 1),
      'public listing fits a mobile viewport without horizontal overflow'
    )
    check(
      Boolean(details?.buttonVisible && details.buttonInViewport),
      'the purchase action remains visible in the mobile viewport'
    )
  } finally {
    await cdp.send('Emulation.clearDeviceMetricsOverride', {}, page.sessionId)
  }
}

async function verifyLocaleLabels(page) {
  await goto(page, '/wallet?tab=orders')
  for (const locale of ACCEPTANCE_LOCALES) {
    const expected = translated(locale, 'My Orders')
    if (!expected) throw new Error(`translation unavailable: ${locale}`)
    await evaluate(
      page,
      `localStorage.setItem('i18nextLng', ${JSON.stringify(locale)})`
    )
    await goto(page, '/wallet?tab=orders')
    const rendered = await waitFor(
      page,
      `document.body.innerText.includes(${JSON.stringify(expected)})`,
      `wallet order label rendered in ${locale}`
    )
    check(rendered, `wallet order label is translated in ${locale}`)
  }
}

async function readClipboard(page) {
  const copied = await waitFor(
    page,
    "typeof window.__marketplaceClipboard === 'string' && window.__marketplaceClipboard.startsWith('sk-')",
    'the key was copied through the console'
  )
  if (!copied) return null
  return evaluate(page, 'window.__marketplaceClipboard')
}

async function relay(key) {
  return relayModel(key, MODEL)
}

async function relayModel(key, model) {
  const response = await fetch(`${BASE}/v1/chat/completions`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${key}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      model,
      messages: [{ role: 'user', content: 'Reply with OK.' }],
      max_tokens: 16,
    }),
  })
  let body
  try {
    body = await response.json()
  } catch {
    body = null
  }
  return { status: response.status, usage: body?.usage ?? null }
}

async function createSellerChannel(sellerToken) {
  await goto(sellerPage, '/marketplace/my/channels')
  await clickButton(sellerPage, 'Add channel')
  const pickerReady = await waitFor(
    sellerPage,
    "document.body.innerText.includes('Choose a provider to configure your channel.')",
    'provider picker opened'
  )
  if (!pickerReady) throw new Error('provider picker unavailable')
  await clickText(sellerPage, 'OpenAI')
  const formReady = await waitFor(
    sellerPage,
    "!!document.querySelector('#seller-channel-form') && !document.querySelector('#seller-channel-form').hidden",
    'seller channel form opened'
  )
  if (!formReady) throw new Error('seller channel form unavailable')
  const channelName = `marketplace-e2e-${Date.now()}`
  await fillByLabel(sellerPage, 'Name', channelName)
  await fillByLabel(sellerPage, 'API Key', PROVIDER_KEY)
  await fillByPlaceholder(sellerPage, 'Select models or add custom ones', MODEL)
  await clickButton(sellerPage, 'Create Channel')
  const created = await waitFor(
    sellerPage,
    `document.body.innerText.includes(${JSON.stringify(channelName)}) && !document.querySelector('#seller-channel-form')?.getClientRects().length`,
    'seller channel saved'
  )
  if (!created) throw new Error('seller channel was not created')
  const channels = items(
    await api(sellerToken, '/api/user/marketplace/channels')
  )
  const channel = channels.find((item) => item.name === channelName)
  check(
    Boolean(channel?.id),
    'seller created the provider channel through the console'
  )
  check(
    Boolean(channel.key_masked && channel.key_masked !== PROVIDER_KEY),
    'seller channel API returns only a masked provider key'
  )

  await goto(sellerPage, '/marketplace/my/channels')
  await clickRowAction(sellerPage, channelName, 'Edit')
  const editReady = await waitFor(
    sellerPage,
    "!!document.querySelector('#seller-channel-form')",
    'saved seller channel editor opened'
  )
  if (!editReady) throw new Error('saved seller channel editor unavailable')
  const modelFetch = waitForNetworkResponse(
    sellerPage,
    (url) =>
      url.endsWith(`/api/user/marketplace/channels/${channel.id}/fetch_models`)
  )
  await clickButton(sellerPage, 'Fetch from Upstream')
  const modelResponse = await modelFetch
  const modelBody = await cdp.send(
    'Network.getResponseBody',
    { requestId: modelResponse.requestId },
    sellerPage.sessionId
  )
  const modelJSON = JSON.parse(modelBody.body)
  check(
    modelResponse.status === 200 &&
      modelJSON.success === true &&
      Array.isArray(modelJSON.data) &&
      modelJSON.data.includes(MODEL),
    'seller fetched the configured model through the channel console'
  )
  await clickButton(sellerPage, 'Cancel')
  await waitFor(
    sellerPage,
    "![...document.querySelectorAll('[role=dialog]')].some((dialog) => dialog.getClientRects().length && dialog.innerText.includes('Fetch Models'))",
    'model discovery dialog closed'
  )
  await clickButton(sellerPage, 'Cancel')

  return { channelName, channelId: channel.id }
}

async function createAndCopyOwnedKey(sellerToken) {
  await goto(sellerPage, '/keys')
  await clickButton(sellerPage, 'Create API Key')
  const formReady = await waitFor(
    sellerPage,
    "!!document.querySelector('#api-key-form')",
    'owned API key form opened'
  )
  if (!formReady) throw new Error('owned API key form unavailable')
  const name = `marketplace-e2e-owned-${Date.now()}`
  await fillByLabel(sellerPage, 'Name', name)
  await selectByLabel(sellerPage, 'Routing source', 'My channels')
  await selectFirstOption(sellerPage, 'My group')
  await clickButton(sellerPage, 'Create API Key')
  const rowReady = await waitFor(
    sellerPage,
    ` [...document.querySelectorAll('tr,[role="row"]')].some((row) => row.innerText.includes(${JSON.stringify(name)}))`,
    'owned API key appeared in the list'
  )
  if (!rowReady) throw new Error('owned API key was not created')
  const copyPoint = await evaluate(
    sellerPage,
    `(() => {
    const row = [...document.querySelectorAll('tr,[role="row"]')]
      .find((item) => item.innerText.includes(${JSON.stringify(name)}))
    if (!row) return false
    const keyCell = [...row.querySelectorAll('td,[role="cell"]')]
      .find((cell) => cell.innerText.includes('sk-'))
    const button = keyCell?.querySelector('button')
    if (!button) return false
    button.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = button.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(sellerPage, copyPoint)))
    throw new Error('owned API key copy control unavailable')
  const key = await readClipboard(sellerPage)
  check(Boolean(key), 'seller copied the owned API key through the key list')
  const tokens = items(await api(sellerToken, '/api/token/?p=1&size=100'))
  const token = tokens.find((item) => item.name === name)
  check(
    Boolean(token?.id && token.route_scope === 'owned' && token.owned_group),
    'seller token is bound to a server-validated owned group'
  )
  return { key, token }
}

async function createAndPublishListing(sellerToken, expectedChannelId) {
  await goto(sellerPage, '/wallet?tab=listings')
  await clickButton(sellerPage, 'Create listing')
  const formReady = await waitFor(
    sellerPage,
    "!!document.querySelector('#seller-listing-form')",
    'seller listing form opened'
  )
  if (!formReady) throw new Error('seller listing form unavailable')

  const title = `Marketplace E2E ${Date.now()}`
  await fillByLabel(sellerPage, 'Title', title)
  await fillByLabel(sellerPage, 'Description', 'Browser acceptance listing')
  await selectByLabel(sellerPage, 'Model', MODEL)
  await fillByLabel(sellerPage, 'Input price', '2')
  await fillByLabel(sellerPage, 'Output price', '8')

  await clickButton(sellerPage, 'Add package')
  await clickButton(sellerPage, 'Add package')
  await fillByLabel(sellerPage, 'Package ID', 'quota-e2e', 0)
  await fillByLabel(sellerPage, 'Quota', '100', 0)
  await fillByLabel(sellerPage, 'Price', '1', 0)

  await fillByLabel(sellerPage, 'Package ID', 'tokens-e2e', 1)
  await selectByLabel(sellerPage, 'Package type', 'Token package', 1)
  await fillByLabel(sellerPage, 'Total tokens', '50000')
  await fillByLabel(sellerPage, 'Price', '1', 1)

  await fillByLabel(sellerPage, 'Package ID', 'time-e2e', 2)
  await selectByLabel(sellerPage, 'Package type', 'Time package', 2)
  await fillByLabel(sellerPage, 'Validity', '3600')
  await selectByLabel(sellerPage, 'Unit', 'seconds', 1)
  await fillByLabel(sellerPage, 'Price', '1', 2)

  await clickButton(sellerPage, 'Save')
  const listingReady = await waitFor(
    sellerPage,
    `document.body.innerText.includes(${JSON.stringify(title)}) && !document.querySelector('#seller-listing-form')?.getClientRects().length`,
    'listing saved'
  )
  if (!listingReady) throw new Error('seller listing was not saved')
  const listings = items(
    await api(sellerToken, '/api/user/marketplace/listings')
  )
  const listing = listings.find((item) => item.title === title)
  check(
    Boolean(listing?.id && listing.channel_id === expectedChannelId),
    'seller listed the channel with quota, token and time packages through the console'
  )

  await clickRowAction(sellerPage, title, 'Publish')
  await waitFor(
    sellerPage,
    "[...document.querySelectorAll('[role=dialog]')].some((dialog) => dialog.getClientRects().length)",
    'publish confirmation opened'
  )
  await clickButton(sellerPage, 'Publish')
  const active = await waitFor(
    sellerPage,
    `(() => { const row = [...document.querySelectorAll('tr,[role="row"]')].find((item) => item.innerText.includes(${JSON.stringify(title)})); return !!row && /active|published/i.test(row.innerText) })()`,
    'listing became active',
    60000
  )
  if (!active) throw new Error('listing did not become active')
  const refreshed = items(
    await api(sellerToken, '/api/user/marketplace/listings')
  ).find((item) => item.id === listing.id)
  check(refreshed?.status === 'active', 'published listing status persisted')
  return { id: listing.id, title }
}

async function purchaseAndCopyBuyerKey(listing, packageIndex) {
  await goto(buyerPage, `/marketplace/listings/${listing.id}`)
  const detailReady = await waitFor(
    buyerPage,
    `document.body.innerText.includes(${JSON.stringify(listing.title)})`,
    'buyer opened the public listing'
  )
  if (!detailReady) throw new Error('public listing detail unavailable')
  await clickButton(buyerPage, 'Purchase')
  const dialogReady = await waitFor(
    buyerPage,
    "[...document.querySelectorAll('[role=dialog]')].some((dialog) => dialog.getClientRects().length)",
    'purchase dialog opened'
  )
  if (!dialogReady) throw new Error('purchase dialog unavailable')
  const choicePoint = await evaluate(
    buyerPage,
    `(() => {
    const choices = [...document.querySelectorAll('[role="radio"]')]
    const choice = choices[${packageIndex}]
    if (!choice) return false
    choice.scrollIntoView({ block: 'center', inline: 'center' })
    const rect = choice.getBoundingClientRect()
    return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 }
  })()`
  )
  if (!(await clickAt(buyerPage, choicePoint)))
    throw new Error('package option unavailable')
  await clickButton(buyerPage, 'Continue')
  await clickButton(buyerPage, 'Confirm purchase')
  const completed = await waitFor(
    buyerPage,
    "document.body.innerText.includes('Purchase completed')",
    'buyer purchase completed',
    60000
  )
  if (!completed) throw new Error('purchase did not complete')
  await clickButton(buyerPage, 'Copy Key')
  const key = await readClipboard(buyerPage)
  check(
    Boolean(key),
    'buyer copied the dedicated marketplace key through the purchase UI'
  )
  await clickButton(buyerPage, 'Done')
  return key
}

async function waitForOrder(buyerToken, listingId, mode, previousIds) {
  const deadline = Date.now() + 15000
  while (Date.now() < deadline) {
    const orders = items(await api(buyerToken, '/api/user/marketplace/orders'))
    const order = orders.find(
      (item) =>
        item.listing_id === listingId &&
        item.mode === mode &&
        !previousIds.has(item.id)
    )
    if (order) return order
    await delay(250)
  }
  throw new Error(`order did not appear: ${mode}`)
}

async function waitForOrderCondition(
  buyerToken,
  orderId,
  predicate,
  label,
  timeoutMs = 15000
) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const order = await api(
      buyerToken,
      `/api/user/marketplace/orders/${orderId}`
    )
    if (predicate(order)) return order
    await delay(500)
  }
  throw new Error(`order condition timed out: ${label}`)
}

async function waitForTimeUsage(buyerToken, orderId) {
  // Marketplace maintenance accrues time orders every five minutes. Allow a full
  // tick plus one minute for scheduler offset and queueing.
  const deadline = Date.now() + 360000
  while (Date.now() < deadline) {
    const order = await api(
      buyerToken,
      `/api/user/marketplace/orders/${orderId}`
    )
    if (Number(order?.served_seconds) > 0) return order
    await delay(5000)
  }
  return null
}

async function main() {
  const dryRun = process.argv.includes('--dry-run')
  const required = [
    ['GATEWAY_URL', BASE],
    ['MARKETPLACE_E2E_SELLER_USERNAME', SELLER.username],
    ['MARKETPLACE_E2E_SELLER_PASSWORD', SELLER.password],
    ['MARKETPLACE_E2E_BUYER_USERNAME', BUYER.username],
    ['MARKETPLACE_E2E_BUYER_PASSWORD', BUYER.password],
    ['MARKETPLACE_E2E_UPSTREAM_API_KEY', PROVIDER_KEY],
  ]
  const missing = required.filter(([, value]) => !value).map(([name]) => name)
  if (BASE) {
    try {
      const gatewayURL = new URL(BASE)
      if (!['http:', 'https:'].includes(gatewayURL.protocol))
        missing.push('GATEWAY_URL (must use HTTP or HTTPS)')
    } catch {
      missing.push('GATEWAY_URL (invalid URL)')
    }
  }
  if (dryRun) {
    if (missing.length) {
      console.log(`UNRUN: missing or invalid environment: ${missing.join(', ')}`)
      notRun = true
      process.exitCode = 2
      return
    }
    console.log('DRY RUN: required environment is present; no browser or gateway requests made')
    notRun = true
    return
  }
  if (missing.length) {
    console.log(`UNRUN: missing required environment: ${missing.join(', ')}`)
    notRun = true
    process.exitCode = 2
    return
  }

  profile = mkdtempSync(join(tmpdir(), 'marketplace-browser-'))
  chrome = spawn(
    CHROME,
    [
      '--headless=new',
      '--remote-debugging-port=0',
      `--user-data-dir=${profile}`,
      '--no-first-run',
      '--no-default-browser-check',
      '--disable-gpu',
      '--window-size=1440,1000',
      '--lang=en-US',
      'about:blank',
    ],
    { stdio: 'ignore' }
  )
  cdp = await CDP.connect(await endpoint())
  sellerPage = await createPage()
  buyerPage = await createPage()
  const sellerTokenPromise = captureLoginToken(
    sellerPage,
    SELLER.username,
    SELLER.password
  )
  const buyerTokenPromise = captureLoginToken(
    buyerPage,
    BUYER.username,
    BUYER.password
  )
  const [sellerToken, buyerToken] = await Promise.all([
    sellerTokenPromise,
    buyerTokenPromise,
  ])
  check(
    Boolean(sellerToken && buyerToken),
    'seller and buyer signed in through isolated browser contexts'
  )

  const [
    sellerSelf,
    buyerSelf,
    sellerChannels,
    buyerChannels,
    sellerListings,
    buyerListings,
    sellerOrders,
    buyerOrders,
  ] = await Promise.all([
    api(sellerToken, '/api/user/self'),
    api(buyerToken, '/api/user/self'),
    api(sellerToken, '/api/user/marketplace/channels'),
    api(buyerToken, '/api/user/marketplace/channels'),
    api(sellerToken, '/api/user/marketplace/listings'),
    api(buyerToken, '/api/user/marketplace/listings'),
    api(sellerToken, '/api/user/marketplace/orders'),
    api(buyerToken, '/api/user/marketplace/orders'),
  ])
  check(
    sellerSelf.role < 10 && buyerSelf.role < 10,
    'both accounts are ordinary users'
  )
  check(
    items(sellerChannels).length === 0 &&
      items(buyerChannels).length === 0 &&
      items(sellerListings).length === 0 &&
      items(buyerListings).length === 0 &&
      items(sellerOrders).length === 0 &&
      items(buyerOrders).length === 0,
    'both users started without marketplace channels, listings or orders'
  )
  const startingBuyerQuota = Number(buyerSelf.quota)

  const { channelName, channelId } = await createSellerChannel(sellerToken)
  evidenceContext.sellerChannel = channelName
  const ownedKey = await createAndCopyOwnedKey(sellerToken)
  const initialOwnedRelay = await relay(ownedKey.key)
  check(
    initialOwnedRelay.status === 200,
    'owned key reached the upstream before publication'
  )

  const listing = await createAndPublishListing(sellerToken, channelId)
  evidenceContext.listingId = listing.id
  const publishedOwnedRelay = await relay(ownedKey.key)
  check(
    publishedOwnedRelay.status === 200,
    'the same owned key still works after publication'
  )
  const publicListing = await api(
    buyerToken,
    `/api/marketplace/listings/${listing.id}`
  )
  const publicListingText = JSON.stringify(publicListing)
  check(
    !publicListingText.includes(PROVIDER_KEY) &&
      !/\"(?:base_url|key|api_key)\"\s*:/i.test(publicListingText),
    'public listing omits upstream credentials and channel connection details'
  )
  await verifyMobileListing(buyerPage, listing)

  const forgedTokenName = `marketplace-e2e-forged-${Date.now()}`
  const forgedGroupAttempt = await callApi(
    buyerToken,
    '/api/token/',
    'POST',
    {
      name: forgedTokenName,
      group: 'default',
      expired_time: -1,
      unlimited_quota: true,
      route_scope: 'owned',
      owned_group: ownedKey.token.owned_group,
    }
  )
  const forgedTokens = items(
    await api(buyerToken, '/api/token/?p=1&size=100')
  )
  const unexpectedForgedToken = forgedTokens.find(
    (token) => token.name === forgedTokenName
  )
  if (unexpectedForgedToken?.id) {
    await callApi(
      buyerToken,
      `/api/token/${unexpectedForgedToken.id}`,
      'DELETE'
    )
  }
  check(
    forgedGroupAttempt.json.success !== true && !unexpectedForgedToken,
    'buyer cannot bind an owned token to the seller channel group'
  )

  const stolenKeyAttempt = await callApi(
    buyerToken,
    `/api/token/${ownedKey.token.id}/key`,
    'POST'
  )
  check(
    stolenKeyAttempt.json.success !== true,
    'buyer cannot retrieve the seller owned token secret'
  )

  const crossOwnerChannelWrite = await callApi(
    buyerToken,
    `/api/user/marketplace/channels/${channelId}`,
    'PUT',
    { name: channelName, models: MODEL }
  )
  check(
    crossOwnerChannelWrite.json.success !== true,
    'buyer cannot update the seller channel'
  )

  const invalidBaseURLName = `marketplace-e2e-http-${Date.now()}`
  const invalidBaseURLAttempt = await callApi(
    sellerToken,
    '/api/user/marketplace/channels',
    'POST',
    {
      name: invalidBaseURLName,
      type: 1,
      key: PROVIDER_KEY,
      models: MODEL,
      upstream_mode: 'official',
      base_url: 'http://127.0.0.1/v1',
    }
  )
  const sellerChannelsAfterInvalidURL = items(
    await api(sellerToken, '/api/user/marketplace/channels')
  )
  const unexpectedHTTPChannel = sellerChannelsAfterInvalidURL.find(
    (channel) => channel.name === invalidBaseURLName
  )
  if (unexpectedHTTPChannel?.id) {
    await callApi(
      sellerToken,
      `/api/user/marketplace/channels/${unexpectedHTTPChannel.id}`,
      'DELETE'
    )
  }
  check(
    invalidBaseURLAttempt.json.success !== true && !unexpectedHTTPChannel,
    'seller cannot attach a loopback HTTP address to a marketplace channel'
  )

  const beforeOrders = items(
    await api(buyerToken, '/api/user/marketplace/orders')
  )
  const previousIds = new Set(beforeOrders.map((order) => order.id))
  const packageRuns = [
    { mode: 'quota', index: 0 },
    { mode: 'tokens', index: 1 },
    { mode: 'time', index: 2 },
  ]
  const buyerKeys = []
  let purchasedQuota = 0

  for (const run of packageRuns) {
    const walletBeforePurchase = Number(
      (await api(buyerToken, '/api/user/self')).quota
    )
    const key = await purchaseAndCopyBuyerKey(listing, run.index)
    const order = await waitForOrder(
      buyerToken,
      listing.id,
      run.mode,
      previousIds
    )
    previousIds.add(order.id)
    const paidQuota = Number(order.paid_quota)
    check(paidQuota > 0, `${run.mode} order records its one-time purchase price`)
    purchasedQuota += paidQuota

    const walletAfterPurchase = Number(
      (await api(buyerToken, '/api/user/self')).quota
    )
    check(
      walletBeforePurchase - walletAfterPurchase === paidQuota,
      `${run.mode} purchase debited exactly its recorded price`
    )

    const response = await relay(key)
    check(
      response.status === 200,
      `buyer ${run.mode} package reached the real upstream`
    )
    const walletAfterRelay = Number(
      (await api(buyerToken, '/api/user/self')).quota
    )
    check(
      walletAfterRelay === walletAfterPurchase,
      `${run.mode} relay did not debit the platform wallet a second time`
    )

    let settledOrder = order
    if (run.mode === 'tokens') {
      settledOrder = await waitForOrderCondition(
        buyerToken,
        order.id,
        (item) => Number(item.used_tokens) > 0,
        'token usage settled'
      )
      check(
        Number(response.usage?.total_tokens) > 0 &&
          Number(settledOrder.used_tokens) === Number(response.usage.total_tokens),
        'token order usage matches the real upstream response'
      )
      check(
        Number(settledOrder.total_tokens) ===
          Number(settledOrder.remaining_tokens) +
            Number(settledOrder.reserved_tokens) +
            Number(settledOrder.used_tokens),
        'token order preserves the total = remaining + reserved + used invariant'
      )
    } else if (run.mode === 'quota') {
      settledOrder = await waitForOrderCondition(
        buyerToken,
        order.id,
        (item) => Number(item.used_quota) > 0,
        'quota usage settled'
      )
      check(Number(settledOrder.used_quota) > 0, 'legacy quota order remains usable')
    } else {
      const settledTime = await waitForTimeUsage(buyerToken, order.id)
      check(
        Number(settledTime?.served_seconds) > 0,
        'time order records served seconds after the real call and maintenance tick'
      )
      settledOrder = settledTime
    }
    if (run.mode === 'tokens') {
      const forbiddenModel = await relayModel(
        key,
        `${MODEL}-outside-marketplace-listing`
      )
      check(
        forbiddenModel.status !== 200,
        'marketplace token cannot call a model outside the purchased listing'
      )
      const afterForbiddenModel = await api(
        buyerToken,
        `/api/user/marketplace/orders/${order.id}`
      )
      check(
        Number(afterForbiddenModel.used_tokens) ===
          Number(settledOrder.used_tokens),
        'a rejected cross-model request does not consume purchased tokens'
      )
    }
    buyerKeys.push({ mode: run.mode, key, orderId: order.id })
    orderEvidence.push({
      id: order.id,
      mode: order.mode,
      status: settledOrder.status,
      paid_quota: paidQuota,
      wallet_before_purchase: walletBeforePurchase,
      wallet_after_purchase: walletAfterPurchase,
      wallet_after_relay: walletAfterRelay,
      upstream_total_tokens: Number(response.usage?.total_tokens || 0),
      used_tokens: Number(settledOrder.used_tokens || 0),
      used_quota: Number(settledOrder.used_quota || 0),
      served_seconds: Number(settledOrder.served_seconds || 0),
    })
  }

  const ledger = items(await api(sellerToken, '/api/user/marketplace/ledger'))
  check(
    orderEvidence.every((order) =>
      ledger.some(
        (entry) =>
          entry.order_id === order.id &&
          entry.type === 'pending' &&
          Number(entry.amount) === order.paid_quota
      )
    ),
    'seller ledger records each browser-created order at its exact purchase price'
  )
  const endingBuyer = await api(buyerToken, '/api/user/self')
  check(
    startingBuyerQuota - Number(endingBuyer.quota) === purchasedQuota,
    'buyer wallet decrease equals the three recorded purchase prices'
  )

  const sellerTokenRead = await callApi(
    sellerToken,
    `/api/user/marketplace/orders/${orderEvidence[0].id}`
  )
  check(
    sellerTokenRead.json.success !== true,
    'seller cannot read a buyer-only order detail'
  )

  await goto(sellerPage, '/wallet?tab=listings')
  await clickRowAction(sellerPage, listing.title, 'Pause')
  await clickButton(sellerPage, 'Pause')
  const paused = await waitFor(
    sellerPage,
    `(() => { const row = [...document.querySelectorAll('tr,[role="row"]')].find((item) => item.innerText.includes(${JSON.stringify(listing.title)})); return !!row && /paused/i.test(row.innerText) })()`,
    'listing paused'
  )
  if (!paused) throw new Error('listing did not pause')
  const pausedOwnedRelay = await relay(ownedKey)
  check(
    pausedOwnedRelay.status === 200,
    'the same owned key still works while the listing is paused'
  )
  for (const { mode, key } of buyerKeys) {
    const pausedBuyerRelay = await relay(key)
    check(
      pausedBuyerRelay.status !== 200,
      `${mode} marketplace key is blocked while its listing is paused`
    )
  }

  await clickRowAction(sellerPage, listing.title, 'Publish')
  await clickButton(sellerPage, 'Publish')
  const resumed = await waitFor(
    sellerPage,
    `(() => { const row = [...document.querySelectorAll('tr,[role="row"]')].find((item) => item.innerText.includes(${JSON.stringify(listing.title)})); return !!row && /active|published/i.test(row.innerText) })()`,
    'listing resumed'
  )
  if (!resumed) throw new Error('listing did not resume')
  const resumedOwnedRelay = await relay(ownedKey)
  check(
    resumedOwnedRelay.status === 200,
    'the same owned key still works after the listing resumes'
  )
  for (const { mode, key } of buyerKeys) {
    const resumedBuyerRelay = await relay(key)
    check(
      resumedBuyerRelay.status === 200,
      `${mode} marketplace key works again after the listing resumes`
    )
  }

  const refundableOrder = buyerKeys.find((item) => item.mode === 'time')
  if (!refundableOrder) throw new Error('time order missing for refund acceptance')
  await goto(sellerPage, '/wallet?tab=listings')
  await clickRowAction(sellerPage, listing.title, 'Pause')
  await clickButton(sellerPage, 'Pause')
  const pausedForRefund = await waitFor(
    sellerPage,
    `(() => { const row = [...document.querySelectorAll('tr,[role="row"]')].find((item) => item.innerText.includes(${JSON.stringify(listing.title)})); return !!row && /paused/i.test(row.innerText) })()`,
    'listing paused before buyer refund'
  )
  if (!pausedForRefund) throw new Error('listing did not pause for refund')

  const balanceBeforeRefund = Number(
    (await api(buyerToken, '/api/user/self')).quota
  )
  await goto(buyerPage, '/wallet?tab=orders')
  await clickRowAction(buyerPage, String(refundableOrder.orderId), 'Refund')
  const refundDialogReady = await waitFor(
    buyerPage,
    "[...document.querySelectorAll('[role=dialog]')].some((dialog) => dialog.getClientRects().length && dialog.innerText.includes('Refund this order?'))",
    'buyer refund confirmation opened'
  )
  if (!refundDialogReady) throw new Error('buyer refund confirmation unavailable')
  const refundResponsePromise = waitForNetworkResponse(
    buyerPage,
    (url) =>
      url.endsWith(
        `/api/user/marketplace/orders/${refundableOrder.orderId}/refund`
      )
  )
  await clickButton(buyerPage, 'Refund')
  const refundResponse = await refundResponsePromise
  const refundBody = await cdp.send(
    'Network.getResponseBody',
    { requestId: refundResponse.requestId },
    buyerPage.sessionId
  )
  const refundJSON = JSON.parse(refundBody.body)
  const refundQuota = Number(refundJSON?.data?.refund_quota)
  const refundedOrder = await waitForOrderCondition(
    buyerToken,
    refundableOrder.orderId,
    (order) => order.status === 'refunded',
    'time order refund completed'
  )
  const balanceAfterRefund = Number(
    (await api(buyerToken, '/api/user/self')).quota
  )
  check(
    refundResponse.status === 200 &&
      refundJSON.success === true &&
      refundQuota > 0 &&
      balanceAfterRefund - balanceBeforeRefund === refundQuota,
    'time refund response and buyer wallet agree on the exact unserved value'
  )
  check(
    refundedOrder.status === 'refunded',
    'buyer orders UI moved the time order to its terminal refunded state'
  )
  const refundedEvidence = orderEvidence.find(
    (order) => order.id === refundableOrder.orderId
  )
  if (refundedEvidence) {
    refundedEvidence.status = refundedOrder.status
    refundedEvidence.refund_quota = refundQuota
  }

  await goto(sellerPage, '/wallet?tab=listings')
  await clickRowAction(sellerPage, listing.title, 'Publish')
  await clickButton(sellerPage, 'Publish')
  const activeAfterRefund = await waitFor(
    sellerPage,
    `(() => { const row = [...document.querySelectorAll('tr,[role="row"]')].find((item) => item.innerText.includes(${JSON.stringify(listing.title)})); return !!row && /active|published/i.test(row.innerText) })()`,
    'listing resumed after refund'
  )
  if (!activeAfterRefund) throw new Error('listing did not resume after refund')
  const ownedAfterRefund = await relay(ownedKey.key)
  check(
    ownedAfterRefund.status === 200,
    'seller owned key remains usable after a buyer order refund'
  )
  for (const { mode, key, orderId } of buyerKeys) {
    const afterRefundRelay = await relay(key)
    check(
      orderId === refundableOrder.orderId
        ? afterRefundRelay.status !== 200
        : afterRefundRelay.status === 200,
      orderId === refundableOrder.orderId
        ? 'refunded time key stays disabled after the listing resumes'
        : `${mode} active order still works after the separate time order refund`
    )
  }

  await verifyLocaleLabels(buyerPage)

  const pageErrorCount = [...pageErrors.values()].reduce(
    (sum, count) => sum + count,
    0
  )
  check(
    pageErrorCount === 0,
    'seller and buyer pages reported no uncaught browser errors'
  )
  check(
    orderEvidence.length === 3,
    'quota, token and time orders have recorded IDs'
  )

}

main()
  .catch((error) => {
    console.error(
      `Browser acceptance stopped: ${error?.message || 'unknown failure'}`
    )
    if (!results.some((item) => item.status === 'FAIL'))
      bad('browser acceptance stopped before all assertions completed')
    process.exitCode = 1
  })
  .finally(() => {
    if (cdp?.ws?.readyState === WebSocket.OPEN) cdp.ws.close()
    if (chrome && !chrome.killed) chrome.kill()
    if (profile) {
      try {
        rmSync(profile, { recursive: true, force: true })
      } catch {}
    }
    if (notRun) return
    const failed = results.filter((item) => item.status === 'FAIL').length
    if (process.env.MARKETPLACE_BROWSER_EVIDENCE_PATH) {
      try {
        writeFileSync(
          process.env.MARKETPLACE_BROWSER_EVIDENCE_PATH,
          JSON.stringify(
            {
              createdAt: new Date().toISOString(),
              result: failed === 0 ? 'PASS' : 'FAIL',
              model: MODEL,
              ...evidenceContext,
              orderEvidence,
              results,
            },
            null,
            2
          ) + '\n',
          'utf8'
        )
      } catch {
        console.error('Browser acceptance evidence could not be written')
      }
    }
    console.log(
      `\nbrowser acceptance: ${results.length - failed} passed, ${failed} failed`
    )
  })
