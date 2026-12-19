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
import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'

import * as marketplaceApi from '../../../api'
import { MarketplaceOrdersProvider } from '../buyer-orders-provider'
import { BuyerOrdersTable } from '../buyer-orders-table'

vi.mock('@lobehub/icons', () => ({}))
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
  useSearch: () => ({}),
  // The table only needs a navigable element; a span keeps the mock honest without
  // asserting anything about routing.
  Link: ({ children }: { children: React.ReactNode }) => <span>{children}</span>,
}))

// On a phone the order list renders as cards rather than a table. The columns marked
// mobileHidden must disappear while the identifying ones stay: a buyer who cannot see
// which key belongs to which order, or how much of it is left, cannot use what they
// bought. This is the marketplace's mobile contract for its main buyer view.
describe('buyer orders on a mobile viewport', () => {
  const i18n = createInstance()
  let client: QueryClient

  beforeEach(async () => {
    Object.defineProperty(window, 'innerWidth', {
      writable: true,
      configurable: true,
      value: 390,
    })
    const original = window.matchMedia
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...original(query),
      // DataTablePage decides on '(max-width: 640px)'; matching a different width
      // here would leave the desktop table rendered and the test meaningless.
      matches: query === '(max-width: 640px)',
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }))
    await i18n.init({
      lng: 'en',
      resources: { en },
      interpolation: { escapeValue: false },
    })
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  })

  afterEach(() => {
    client.clear()
    vi.restoreAllMocks()
  })

  const order = (overrides: Record<string, unknown> = {}) => ({
    id: 7,
    listing_id: 3,
    listing_title: 'Cheap tokens',
    buyer_id: 2,
    seller_id: 1,
    token_id: 11,
    token_name: 'Marketplace: Cheap tokens',
    token_key_masked: 'abcd**********wxyz',
    mode: 'tokens',
    total_quota: 0,
    remain_quota: 0,
    used_quota: 0,
    total_tokens: 100000,
    remaining_tokens: 98500,
    used_tokens: 1500,
    reserved_tokens: 0,
    duration_seconds: 0,
    served_seconds: 0,
    max_requests_per_minute: 0,
    max_concurrency: 0,
    paid_quota: 400,
    status: 'active',
    created_time: 1791968505,
    expired_time: 0,
    closed_time: 0,
    model_count: 1,
    models: ['gpt-4o'],
    ...overrides,
  })

  const renderTable = (rows: ReturnType<typeof order>[]) => {
    // The table owns its query, so the data has to arrive through the API module.
    vi.spyOn(marketplaceApi, 'getBuyerOrders').mockResolvedValue({
      success: true,
      message: '',
      data: { page: 1, page_size: 20, total: rows.length, items: rows },
    } as never)
    return render(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <MarketplaceOrdersProvider>
            <BuyerOrdersTable
              search={{ page: 1, pageSize: 20 }}
              onSearchChange={vi.fn()}
            />
          </MarketplaceOrdersProvider>
        </I18nextProvider>
      </QueryClientProvider>
    )
  }

  it('keeps the identifying fields and drops the desktop-only ones', async () => {
    renderTable([order()])

    expect(await screen.findByText('Cheap tokens')).toBeInTheDocument()
    expect(screen.getByText(/Token package/)).toBeInTheDocument()
    expect(screen.getAllByText(/abcd\*+wxyz/).length).toBeGreaterThan(0)
    // "Models" is marked mobileHidden, so its header must not be rendered in cards.
    expect(screen.queryByText('Models')).not.toBeInTheDocument()
  })
})
