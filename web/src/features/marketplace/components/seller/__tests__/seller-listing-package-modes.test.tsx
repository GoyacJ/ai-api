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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { UNBOUNDED_LISTING_LIMITS } from '../../../lib/validation'
import type { SellerChannel, SellerListing } from '../../../types'
import { SellerListingMutateDrawer } from '../seller-listing-mutate-drawer'
import { SellerListingsProvider } from '../seller-listings-provider'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const channels: SellerChannel[] = [
  {
    id: 3,
    type: 1,
    name: 'My OpenAI channel',
    models: 'gpt-4o',
    group: 'default',
    status: 1,
    key_masked: 'sk-one',
    base_url: '',
    trust_level: 1,
    created_time: 100,
    listing_id: 0,
  },
]

/** A listing as the server sends it: quota units, no display conversion. */
const listing: SellerListing = {
  id: 9,
  seller_id: 5,
  channel_id: 3,
  fee_rate: 0.1,
  title: 'Cheap GPT',
  description: '',
  upstream_mode: 'official',
  risk_label: 'official_upstream',
  status: 'draft',
  created_time: 100,
  updated_time: 200,
  stats: {
    completed_orders: 0,
    refunded_orders: 0,
    outstanding_orders: 0,
    refund_rate: 0,
    probe_success_total: 0,
    probe_failure_total: 0,
    probe_consecutive_failures: 0,
    probe_success_rate: 0,
    last_probe_time: 0,
    last_probe_model: '',
    last_probe_error: '',
  },
  models: [{ model: 'gpt-4o', input_price: 2.5, output_price: 10 }],
  packages: [
    {
      id: 'legacy',
      mode: 'quota',
      quota: 500_000,
      total_tokens: 0,
      duration_seconds: 86_400,
      price: 100_000,
      max_requests_per_minute: 0,
      max_concurrency: 0,
    },
  ],
}

function renderDrawer(currentRow?: SellerListing) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SellerListingsProvider>
          <SellerListingMutateDrawer
            open
            onOpenChange={() => undefined}
            currentRow={currentRow}
            channels={channels}
            limits={{
              ...UNBOUNDED_LISTING_LIMITS,
              maxTokens: 1_000_000_000,
              maxRequestsPerMinute: 6_000,
              maxConcurrency: 100,
            }}
          />
        </SellerListingsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

/** Fill the fields every mode requires, so only the packages vary. */
async function fillRequiredListingFields(user: ReturnType<typeof userEvent.setup>) {
  await user.type(screen.getByLabelText('Title'), 'Cheap GPT')
  await user.click(screen.getByRole('combobox', { name: 'Model' }))
  await user.click(await screen.findByRole('option', { name: 'gpt-4o' }))
}

const postSpy = vi.fn()
const putSpy = vi.fn()

beforeEach(() => {
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  postSpy.mockReset()
  putSpy.mockReset()
  postSpy.mockResolvedValue({ data: { success: true, data: {} } })
  putSpy.mockResolvedValue({ data: { success: true, data: {} } })
  vi.spyOn(api, 'post').mockImplementation(postSpy)
  vi.spyOn(api, 'put').mockImplementation(putSpy)
  // The drawer reads the server's endpoint eligibility list to warn about the
  // endpoints a token package cannot sell.
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        endpoints: [
          { endpoint: 'chat_completions', modes: ['quota', 'tokens', 'time'] },
          { endpoint: 'images', modes: ['quota', 'time'] },
        ],
      },
    },
  } as never)
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

it('submits a token package with its token total and no quota for that package', async () => {
  const user = userEvent.setup()
  renderDrawer()
  await fillRequiredListingFields(user)
  await user.click(screen.getByRole('combobox', { name: 'Package type' }))
  await user.click(await screen.findByRole('option', { name: 'Token package' }))

  // The mode swap must remove the quota field entirely, not just ignore it.
  expect(screen.queryByLabelText(/^Quota/)).not.toBeInTheDocument()
  const tokens = screen.getByLabelText('Total tokens')
  await user.clear(tokens)
  await user.type(tokens, '2500000')

  // A fixed-price package must be paid for: a zero price would sell the whole
  // token allowance for free, and the server rejects it.
  const price = screen.getByLabelText(/^Price/)
  await user.clear(price)
  await user.type(price, '12.5')

  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
  const payload = postSpy.mock.calls[0][1] as {
    packages: Array<Record<string, unknown>>
  }
  // Token counts are sent verbatim; the quota and limit fields of the other
  // modes are omitted so the server never sees two modes in one package.
  expect(payload.packages[0]).toMatchObject({
    id: 'package-1',
    mode: 'tokens',
    total_tokens: 2_500_000,
  })
  expect(payload.packages[0].price).toBeGreaterThan(0)
  expect(payload.packages[0]).not.toHaveProperty('quota')
  expect(payload.packages[0]).not.toHaveProperty('duration_seconds')
})

it('refuses to submit a time package without a price', async () => {
  const user = userEvent.setup()
  renderDrawer()
  await fillRequiredListingFields(user)

  await user.click(screen.getByRole('combobox', { name: 'Package type' }))
  await user.click(await screen.findByRole('option', { name: 'Time package' }))

  await user.type(screen.getByLabelText('Max requests per minute'), '120')
  await user.type(screen.getByLabelText('Max concurrency'), '4')

  // The default price is zero. Submitting must be refused locally rather than
  // accepted here and rejected by the server, which is the bug this guards.
  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() =>
    expect(screen.getByText('Package price must be greater than 0')).toBeInTheDocument()
  )
  expect(postSpy).not.toHaveBeenCalled()
})

it('submits a time package with its rate and concurrency limits', async () => {
  const user = userEvent.setup()
  renderDrawer()
  await fillRequiredListingFields(user)

  await user.click(screen.getByRole('combobox', { name: 'Package type' }))
  await user.click(await screen.findByRole('option', { name: 'Time package' }))

  await user.type(screen.getByLabelText('Max requests per minute'), '120')
  await user.type(screen.getByLabelText('Max concurrency'), '4')
  const price = screen.getByLabelText(/^Price/)
  await user.clear(price)
  await user.type(price, '9.5')

  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
  const payload = postSpy.mock.calls[0][1] as {
    packages: Array<Record<string, unknown>>
  }
  expect(payload.packages[0]).toMatchObject({
    id: 'package-1',
    mode: 'time',
    max_requests_per_minute: 120,
    max_concurrency: 4,
  })
  expect(payload.packages[0].price).toBeGreaterThan(0)
  expect(payload.packages[0].duration_seconds).toBe(30 * 86400)
  expect(payload.packages[0]).not.toHaveProperty('total_tokens')
  expect(payload.packages[0]).not.toHaveProperty('quota')
})

it('keeps a token package from carrying a validity the mode does not have', async () => {
  const user = userEvent.setup()
  renderDrawer()
  await fillRequiredListingFields(user)

  await user.click(screen.getByRole('combobox', { name: 'Package type' }))
  await user.click(await screen.findByRole('option', { name: 'Token package' }))

  // Token packages never expire, so no validity field is offered at all.
  expect(screen.queryByLabelText('Validity')).not.toBeInTheDocument()
})

it('loads a legacy listing package as the legacy quota mode and resubmits it unchanged', async () => {
  const user = userEvent.setup()
  renderDrawer(listing)

  expect(
    screen.getByRole('combobox', { name: 'Package type' })
  ).toHaveTextContent('Legacy quota package')

  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(putSpy).toHaveBeenCalledTimes(1))
  const payload = putSpy.mock.calls[0][1] as {
    packages: Array<Record<string, unknown>>
  }
  // Quota and price round-trip through the display-amount conversion and come
  // back as the same quota units the server sent.
  expect(payload.packages[0]).toMatchObject({
    id: 'legacy',
    mode: 'quota',
    quota: 500_000,
    price: 100_000,
    duration_seconds: 86_400,
  })
  expect(payload.packages[0]).not.toHaveProperty('total_tokens')
})

it('switching back to the legacy mode clears the token total it replaced', async () => {
  const user = userEvent.setup()
  renderDrawer()

  await fillRequiredListingFields(user)
  const modeSelect = screen.getByRole('combobox', { name: 'Package type' })
  await user.click(modeSelect)
  await user.click(await screen.findByRole('option', { name: 'Token package' }))
  const tokens = screen.getByLabelText('Total tokens')
  await user.clear(tokens)
  await user.type(tokens, '750000')

  await user.click(screen.getByRole('combobox', { name: 'Package type' }))
  await user.click(
    await screen.findByRole('option', { name: 'Legacy quota package' })
  )
  await user.type(screen.getByLabelText(/^Quota/), '1')

  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(postSpy).toHaveBeenCalledTimes(1))
  const payload = postSpy.mock.calls[0][1] as {
    packages: Array<Record<string, unknown>>
  }
  expect(payload.packages[0].mode).toBe('quota')
  expect(payload.packages[0]).not.toHaveProperty('total_tokens')
  expect(payload.packages[0].quota).toBeGreaterThan(0)
})

it('warns the seller which endpoints a token package cannot sell', async () => {
  renderDrawer()

  // The seller must see this before building a token package; otherwise the refusal
  // only surfaces on the buyer's first call.
  expect(
    await screen.findByText('Endpoints not sold in a token package')
  ).toBeInTheDocument()
  // The server publishes stable endpoint keys; the UI must translate them.
  expect(screen.getByText('Images')).toBeInTheDocument()
})
