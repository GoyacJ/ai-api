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
import { marketplaceQueryKeys } from '../../../query-keys'
import type { SellerListing } from '../../../types'
import { SellerListingsBody } from '../seller-listings-body'
import { SellerListingsProvider } from '../seller-listings-provider'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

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

function renderBody() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SellerListingsProvider>
          <SellerListingsBody limits={UNBOUNDED_LISTING_LIMITS} />
        </SellerListingsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  return client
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
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        endpoints: [{ endpoint: 'chat_completions', modes: ['quota', 'tokens', 'time'] }],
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

// The listing table's row actions select a listing and open the shared drawer in
// update mode. The test drives the real host (SellerListingsBody) rather than the
// drawer alone, because the wiring between them is exactly what regressed: without
// currentRow the drawer treats an edit as a create and issues a POST.
it('opens the shared drawer in update mode when a listing row is edited', async () => {
  const user = userEvent.setup()
  const client = renderBody()
  // The table reads its rows straight from the query data (a flat array).
  client.setQueryData(
    [...marketplaceQueryKeys.sellerListings(), 0],
    { success: true, data: [listing] }
  )

  await user.click(await screen.findByRole('button', { name: 'Edit' }))

  // The selected listing's title is loaded into the form: proof the drawer is
  // editing this row rather than starting from blank defaults.
  await waitFor(() =>
    expect(screen.getByLabelText('Title')).toHaveValue('Cheap GPT')
  )

  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(putSpy).toHaveBeenCalledTimes(1))
  expect(postSpy).not.toHaveBeenCalled()
})
