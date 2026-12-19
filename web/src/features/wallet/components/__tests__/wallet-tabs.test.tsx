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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { SectionPageLayout } from '@/components/layout'
import { UNBOUNDED_LISTING_LIMITS } from '@/features/marketplace/lib'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { WalletTab } from '../../lib/wallet-tabs'
import { WalletTabbedSection } from '../wallet-tabbed-section'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const clients: QueryClient[] = []

/** Minimal seller channel so the listings tab's create action is enabled. */
const sellerChannel = {
  id: 7,
  name: 'Existing channel',
  type: 1,
  models: 'gpt-4o',
  group: 'default',
  status: 2,
  key_masked: 'sk-****',
  trust_level: 0,
  created_time: 0,
  listing_id: 0,
}

/**
 * Harness that mirrors the route: the active tab lives outside the component,
 * exactly as the `?tab=` search parameter owns it.
 */
function TabHarness(props: { initialTab?: WalletTab }) {
  const [tab, setTab] = useState<WalletTab>(props.initialTab ?? 'wallet')
  return (
    <SectionPageLayout fixedContent>
      <SectionPageLayout.Title>Wallet</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <WalletTabbedSection
          tab={tab}
          onTabChange={setTab}
          limits={UNBOUNDED_LISTING_LIMITS}
          overview={<p>Top-up overview</p>}
        />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function renderTabs(initialTab?: WalletTab) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  // The marketplace is on, so the orders/earnings tabs request normally.
  client.setQueryData(['status'], { marketplace_enabled: true })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TabHarness initialTab={initialTab} />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'seller', role: 1 })
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url.startsWith('/api/user/marketplace/orders')) {
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    if (url.startsWith('/api/user/marketplace/ledger/summary')) {
      return {
        data: {
          success: true,
          data: { pending: 0, available: 0, held: 0, withdrawable: 0 },
        },
      }
    }
    if (url.startsWith('/api/user/marketplace/ledger')) {
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    if (url.startsWith('/api/user/channels/')) {
      return {
        data: { success: true, data: { items: [sellerChannel], total: 1 } },
      }
    }
    if (url.startsWith('/api/user/plans')) {
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    if (url.startsWith('/api/channel/models')) {
      return { data: { success: true, data: [{ id: 'gpt-4o' }] } }
    }
    return { data: { success: true, data: [] } }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
})

it('lands on the wallet tab so top-up stays the default view', () => {
  renderTabs()
  expect(screen.getByText('Top-up overview')).toBeInTheDocument()
})

it('opens the tab named by the URL instead of the default one', async () => {
  renderTabs('earnings')
  expect(await screen.findByText('No ledger entries yet')).toBeVisible()
  // Inactive panels are unmounted, not merely hidden: several mounted tables
  // each portal their own pagination into the single page footer, which showed
  // duplicate bars on every tab.
  expect(screen.queryByText('Top-up overview')).toBeNull()
})

it('reports tab changes so the route can persist them in the URL', async () => {
  const user = userEvent.setup()
  renderTabs()
  await user.click(screen.getByRole('tab', { name: 'My Orders' }))
  expect(screen.queryByText('Top-up overview')).toBeNull()
  expect(screen.getByRole('tab', { name: 'My Orders' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
})

it('opens the plan editor from the legacy wallet listings tab', async () => {
  const user = userEvent.setup()
  renderTabs('listings')

  // The action and the drawer must share dialog state: without one provider
  // around both, clicking create would do nothing.
  const create = await screen.findByRole('button', { name: 'Create Plan' })
  await user.click(create)
  expect(await screen.findByRole('dialog')).toBeInTheDocument()
})

it('renders one pagination bar per tab, not one per mounted table', async () => {
  // Regression: the orders and listings tables each portal their pagination
  // into the wallet's single page footer. While every tab stayed mounted, both
  // tables appended a bar at once, so each tab showed the footer stacked twice.
  //
  // The assertion counts the tables that rendered a `tbody` inside the footer
  // ... which is a portal, so instead count the pagination page-size selects:
  // `DataTablePagination` renders exactly one per mounted table.
  const user = userEvent.setup()
  renderTabs()

  for (const tab of ['My Orders', 'Personal plans']) {
    await user.click(screen.getByRole('tab', { name: tab }))
    // Scope to the page footer: that is where every table's pagination lands.
    const footer = document.querySelector('.empty\\:hidden')
    expect(footer, 'the layout must expose a page footer').not.toBeNull()
    expect(
      footer?.querySelectorAll('[data-slot="select-trigger"]').length,
      `${tab} must contribute exactly one pagination bar to the footer`
    ).toBe(1)
  }
})

it('only requests the active tab so opening the wallet is not four queries', async () => {
  // The same unmounting keeps the inactive tabs from fetching: /wallet must not
  // pull orders, listings and the ledger just because it was opened.
  renderTabs('wallet')
  const requested = vi.mocked(api.get).mock.calls.map(([url]) => String(url))
  expect(requested.some((url) => url.startsWith('/api/user/marketplace'))).toBe(
    false
  )
})

it('renders exactly one page shell and header for the wallet route', () => {
  renderTabs('orders')
  // One <main> and one level-2 title: the wallet's. A tab body that embedded a
  // whole marketplace page would add a second of each.
  expect(screen.getAllByRole('main')).toHaveLength(1)
  expect(screen.getAllByRole('heading', { level: 2 })).toHaveLength(1)
})
