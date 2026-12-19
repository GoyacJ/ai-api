/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import * as keysApi from '@/features/keys/api'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { purchaseOrder } from '../../api'
import {
  marketplaceOrderSchema,
  publicListingSchema,
  type MarketplaceOrder,
  type MarketplaceEndpointEligibility,
} from '../../types'
import { OrderTokenCell } from '../buyer/order-token-cell'
import { OrderUsageBar } from '../buyer/order-usage-bar'
import { ListingEndpointEligibility } from '../listing-endpoint-eligibility'
import { PurchaseDialog } from '../purchase-dialog'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return { ...actual, purchaseOrder: vi.fn() }
})

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

/**
 * Raw listing payloads as the Go backend sends them.
 *
 * The first two deliberately carry no `mode` on their packages: that is the
 * legacy shape written before packages had modes, and the schema has to keep
 * parsing it while reporting the legacy `quota` mode.
 */
const listing = publicListingSchema.parse({
  id: 42,
  title: 'Cheap GPT tokens',
  upstream_mode: 'official',
  risk_label: 'official_upstream',
  status: 'active',
  created_time: 1_700_000_000,
  updated_time: 1_700_000_000,
  stats: {},
  models: [],
  packages: [
    { id: 'starter', quota: 500_000, duration_seconds: 86_400, price: 100_000 },
    {
      id: 'pro',
      quota: 5_000_000,
      duration_seconds: 2_592_000,
      price: 800_000,
    },
  ],
})

const legacyListing = publicListingSchema.parse({
  id: 43,
  title: 'Legacy quota listing',
  upstream_mode: 'official',
  risk_label: 'official_upstream',
  status: 'active',
  created_time: 1_700_000_000,
  updated_time: 1_700_000_000,
  stats: {},
  models: [],
  packages: [
    { id: 'legacy', quota: 500_000, duration_seconds: 86_400, price: 100_000 },
  ],
})

const tokenListing = publicListingSchema.parse({
  id: 44,
  title: 'Token listing',
  upstream_mode: 'official',
  risk_label: 'official_upstream',
  status: 'active',
  created_time: 1_700_000_000,
  updated_time: 1_700_000_000,
  stats: {},
  models: [],
  packages: [
    {
      id: 'token-pack',
      mode: 'tokens',
      quota: 0,
      total_tokens: 2_000_000,
      duration_seconds: 0,
      price: 50_000,
      max_requests_per_minute: 0,
      max_concurrency: 0,
    },
  ],
})

const timeListing = publicListingSchema.parse({
  id: 45,
  title: 'Time listing',
  upstream_mode: 'official',
  risk_label: 'official_upstream',
  status: 'active',
  created_time: 1_700_000_000,
  updated_time: 1_700_000_000,
  stats: {},
  models: [],
  packages: [
    {
      id: 'time-pack',
      mode: 'time',
      quota: 0,
      total_tokens: 0,
      duration_seconds: 86_400,
      price: 70_000,
      max_requests_per_minute: 60,
      max_concurrency: 3,
    },
  ],
})

/** A legacy order: no `mode`, so its quantities stay the quota fields. */
const completedOrder = marketplaceOrderSchema.parse({
  id: 7,
  listing_id: 42,
  listing_title: listing.title,
  buyer_id: 1,
  seller_id: 2,
  token_id: 99,
  token_name: 'Marketplace: Cheap GPT tokens',
  token_key_masked: 'sk-abc********wxyz',
  total_quota: 500_000,
  remain_quota: 500_000,
  used_quota: 0,
  paid_quota: 100_000,
  status: 'active',
  created_time: 1_700_000_000,
  expired_time: 1_700_086_400,
  closed_time: 0,
  model_count: 1,
  models: ['gpt-4o'],
})

const legacyOrder: MarketplaceOrder = completedOrder

const tokenOrder: MarketplaceOrder = marketplaceOrderSchema.parse({
  ...completedOrder,
  id: 8,
  listing_id: 44,
  mode: 'tokens',
  total_quota: 0,
  remain_quota: 0,
  used_quota: 0,
  total_tokens: 2_000_000,
  remaining_tokens: 1_500_000,
  used_tokens: 500_000,
  duration_seconds: 0,
  expired_time: 0,
})

const timeOrder: MarketplaceOrder = marketplaceOrderSchema.parse({
  ...completedOrder,
  id: 9,
  listing_id: 45,
  mode: 'time',
  total_quota: 0,
  remain_quota: 0,
  used_quota: 0,
  total_tokens: 0,
  remaining_tokens: 0,
  used_tokens: 0,
  duration_seconds: 86_400,
  served_seconds: 21_600,
  max_requests_per_minute: 60,
  max_concurrency: 3,
})

const purchaseOrderMock = vi.mocked(purchaseOrder)

function renderDialog(target: typeof listing = listing) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const onPurchased = vi.fn()
  const rendered = render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <PurchaseDialog
          open
          onOpenChange={() => undefined}
          listing={target}
          onPurchased={onPurchased}
        />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return { onPurchased, unmount: rendered.unmount }
}

beforeEach(() => {
  window.sessionStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 77, username: 'buyer', role: 1 })
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  purchaseOrderMock.mockReset()
})

afterEach(() => {
  window.sessionStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

describe('marketplace purchase flow', () => {
  it('charges the selected package and shows the minted token on success', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({
      success: true,
      data: completedOrder,
    })
    const { onPurchased } = renderDialog()

    // Package selection: the cheapest package is preselected.
    const radios = screen.getAllByRole('radio')
    expect(radios).toHaveLength(2)
    expect(radios.at(0)).toHaveAttribute('aria-checked', 'true')

    // Selecting the larger package is what the purchase must send.
    await user.click(radios.at(1) as HTMLElement)
    expect(radios.at(1)).toHaveAttribute('aria-checked', 'true')

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.getByText('Confirm purchase')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() =>
      expect(purchaseOrderMock).toHaveBeenCalledWith(
        expect.objectContaining({
          listing_id: 42,
          package_id: 'pro',
          idempotency_key: expect.any(String),
        })
      )
    )
    // Success state: the minted token and its masked key are shown.
    expect(await screen.findByText('Purchase completed')).toBeInTheDocument()
    expect(screen.getByText('sk-abc********wxyz')).toBeInTheDocument()
    expect(onPurchased).toHaveBeenCalledWith(completedOrder)
    // The buyer also gets a callable endpoint they can paste into a client, taken
    // from the same server address the API-keys page uses.
    expect(screen.getByText(/\/v1\/chat\/completions$/)).toBeInTheDocument()
  })

  it('keeps the confirm step and reports the server refusal without a success state', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({
      success: false,
      message: '额度不足，无法购买该套餐',
    })
    const { onPurchased } = renderDialog()

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() => expect(purchaseOrderMock).toHaveBeenCalledTimes(1))
    expect(screen.queryByText('Purchase completed')).not.toBeInTheDocument()
    expect(onPurchased).not.toHaveBeenCalled()
  })

  it('reuses the purchase key after the server commits but the response is lost', async () => {
    const user = userEvent.setup()
    purchaseOrderMock
      .mockRejectedValueOnce(new Error('connection reset after commit'))
      .mockResolvedValueOnce({ success: true, data: completedOrder })
    const firstDialog = renderDialog()

    await user.click(screen.getAllByRole('radio').at(1) as HTMLElement)
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))
    await waitFor(() => expect(purchaseOrderMock).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Confirm purchase' })
      ).toBeEnabled()
    )
    const firstRequest = purchaseOrderMock.mock.calls[0][0]
    expect(firstRequest.idempotency_key).toEqual(expect.any(String))
    expect(window.sessionStorage.length).toBe(1)

    firstDialog.unmount()
    renderDialog()
    expect(screen.getAllByRole('radio').at(1)).toHaveAttribute(
      'aria-checked',
      'true'
    )
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() => expect(purchaseOrderMock).toHaveBeenCalledTimes(2))
    expect(purchaseOrderMock.mock.calls[1][0]).toEqual(
      expect.objectContaining({
        listing_id: 42,
        package_id: 'pro',
        idempotency_key: firstRequest.idempotency_key,
      })
    )
    expect(await screen.findByText('Purchase completed')).toBeInTheDocument()
    expect(window.sessionStorage.length).toBe(0)
  })
})

describe('marketplace package mode rendering', () => {
  it('shows a legacy package without a mode as the legacy quota package, never as tokens', async () => {
    renderDialog(legacyListing)

    // The mode badge names it as the legacy package rather than a token total,
    // and the 500,000 quota units render as $1.00 of display money, exactly as
    // they did before modes existed.
    expect(screen.getByText('Legacy quota package')).toBeInTheDocument()
    expect(screen.queryByText('Token package')).not.toBeInTheDocument()
    expect(screen.queryByText(/tokens/)).not.toBeInTheDocument()
    // 500,000 quota units are $1.00 of display money, exactly as this package
    // rendered before modes existed.
    expect(screen.getByText('$1')).toBeInTheDocument()
  })

  it('shows a token package as a token total and never formats it as currency', async () => {
    renderDialog(tokenListing)

    expect(screen.getByText('Token package')).toBeInTheDocument()
    // 2,000,000 tokens is a count, not an amount. `formatQuota` would have
    // rendered the same number as $4.00, so the token label is the contract
    // that the count never went through the money formatter.
    const quantities = screen.getAllByText(/2M tokens/)
    expect(quantities.length).toBeGreaterThan(0)
    // 2,000,000 quota units would have been $4 through the money formatter;
    // the token total must never appear that way.
    expect(screen.queryByText('$4')).not.toBeInTheDocument()
    // The price alone is money.
    expect(screen.getByText('$0.1')).toBeInTheDocument()
  })

  it('shows a time package with its validity and per-order limits', async () => {
    renderDialog(timeListing)

    expect(screen.getByText('Time package')).toBeInTheDocument()
    // The selection row states the validity and the per-order limits together.
    expect(
      screen.getByText(/Valid for 1 days .* 60 requests\/min, 3 concurrent/)
    ).toBeInTheDocument()
  })

  it('submits the token package id when a token package is chosen', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({ success: true, data: tokenOrder })
    renderDialog(tokenListing)

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() =>
      expect(purchaseOrderMock).toHaveBeenCalledWith(
        expect.objectContaining({
          listing_id: 44,
          package_id: 'token-pack',
          idempotency_key: expect.any(String),
        })
      )
    )
    expect(await screen.findByText('Purchase completed')).toBeInTheDocument()
  })

  it('reports a token order in tokens on the success step', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({ success: true, data: tokenOrder })
    renderDialog(tokenListing)

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    expect(await screen.findByText('Purchase completed')).toBeInTheDocument()
    // The minted order shows its token total, not the legacy quota field.
    expect(screen.getByText('2M tokens')).toBeInTheDocument()
  })

  it('submits the time package id when a time package is chosen', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({ success: true, data: timeOrder })
    renderDialog(timeListing)

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() =>
      expect(purchaseOrderMock).toHaveBeenCalledWith(
        expect.objectContaining({
          listing_id: 45,
          package_id: 'time-pack',
          idempotency_key: expect.any(String),
        })
      )
    )
    expect(await screen.findByText('Purchase completed')).toBeInTheDocument()
  })
})

describe('marketplace order usage by mode', () => {
  it('shows remaining and total tokens for a token order and no currency', () => {
    render(
      <I18nextProvider i18n={i18n}>
        <OrderUsageBar order={tokenOrder} />
      </I18nextProvider>
    )

    expect(screen.getByText('1.5M tokens')).toBeInTheDocument()
    expect(screen.getByText(/500K tokens \/ 2M tokens/)).toBeInTheDocument()
    // The order's legacy quota fields are zero; a quota formatter would have
    // rendered them as $0.00 instead of token counts.
    expect(screen.queryByText(/\$/)).not.toBeInTheDocument()
    const bar = screen.getByRole('progressbar')
    expect(bar).toHaveAttribute('aria-valuenow', '25')
    expect(bar).toHaveAttribute('aria-valuemin', '0')
    expect(bar).toHaveAttribute('aria-valuemax', '100')
  })

  it('shows remaining and total time for a time order', () => {
    render(
      <I18nextProvider i18n={i18n}>
        <OrderUsageBar order={timeOrder} />
      </I18nextProvider>
    )

    // 86400 total seconds with 21600 served leaves 64800 seconds.
    expect(screen.getByText('18 hours')).toBeInTheDocument()
    expect(screen.getByText(/6 hours \/ 1 days/)).toBeInTheDocument()
    expect(screen.getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '25'
    )
  })

  it('shows remaining and total quota for a legacy order with no mode', () => {
    render(
      <I18nextProvider i18n={i18n}>
        <OrderUsageBar order={legacyOrder} />
      </I18nextProvider>
    )

    expect(screen.getByRole('progressbar')).toHaveAttribute(
      'aria-valuenow',
      '0'
    )
    expect(screen.queryByText(/tokens/)).not.toBeInTheDocument()
  })
})

describe('marketplace purchase step transitions', () => {
  it('leaves the charge untouched until the buyer confirms', async () => {
    const user = userEvent.setup()
    const postSpy = vi.spyOn(api, 'post')
    renderDialog()

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(postSpy).not.toHaveBeenCalled()
    expect(screen.getByText('Confirm purchase')).toBeInTheDocument()
  })
})

describe('marketplace order token cell', () => {
  it('fetches the full key only when the buyer copies it', async () => {
    const user = userEvent.setup()
    const fetchSpy = vi
      .spyOn(keysApi, 'fetchTokenKey')
      .mockResolvedValue({ success: true, data: { key: 'real-key-value' } })
    const copy = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)

    render(
      <I18nextProvider i18n={i18n}>
        <OrderTokenCell
          tokenId={99}
          masked='sk-abc********wxyz'
          tokenName='Marketplace: Cheap GPT tokens'
        />
      </I18nextProvider>
    )

    // Listing the row must not download the usable secret.
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(screen.getByText('sk-abc********wxyz')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Copy Key' }))
    await waitFor(() => expect(fetchSpy).toHaveBeenCalledWith(99))
    await waitFor(() => expect(copy).toHaveBeenCalledWith('sk-real-key-value'))
  })
})

describe('listing endpoint eligibility notice', () => {
  const renderNotice = (endpoints: MarketplaceEndpointEligibility[]) =>
    render(
      <I18nextProvider i18n={i18n}>
        <ListingEndpointEligibility endpoints={endpoints} />
      </I18nextProvider>
    )

  it('names the endpoints a token package cannot sell', () => {
    // Endpoints arrive as the server's stable keys and are translated for display.
    renderNotice([
      { endpoint: 'chat_completions', modes: ['quota', 'tokens', 'time'] },
      { endpoint: 'images', modes: ['quota', 'time'] },
      { endpoint: 'audio', modes: ['quota', 'time'] },
    ])
    // The buyer needs to know which endpoints are excluded before choosing a mode.
    expect(
      screen.getByText('Endpoints not sold in a token package')
    ).toBeInTheDocument()
    expect(screen.getByText('Images · Audio')).toBeInTheDocument()
  })

  it('renders nothing when every endpoint is sellable in every mode', () => {
    const { container } = renderNotice([
      { endpoint: 'chat_completions', modes: ['quota', 'tokens', 'time'] },
    ])
    expect(container).toBeEmptyDOMElement()
  })
})
