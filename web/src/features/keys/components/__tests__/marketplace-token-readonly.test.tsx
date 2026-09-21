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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeysProvider } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const regularKey = apiKeySchema.parse({
  id: 7,
  name: 'regular key',
  key: 'demo********1234',
  status: 1,
  remain_quota: 40_000_000,
  used_quota: 60_000_000,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 0,
  accessed_time: 0,
  group: 'default',
  model_limits_enabled: false,
})

const marketplaceKey = apiKeySchema.parse({
  ...regularKey,
  id: 8,
  name: 'Marketplace: Cheap tokens',
  group: 'marketplace-3',
  marketplace_token: true,
  marketplace_order_id: 42,
})

const clients: QueryClient[] = []

async function renderKeysPage(keys: ApiKey[]) {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url.startsWith('/api/token/')) {
      return {
        data: { success: true, data: { items: keys, total: keys.length } },
      }
    }
    return { data: { success: true, data: { default: { ratio: 1 } } } }
  })
  vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, data: marketplaceKey },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'fake-key-for-test-only' } },
  })

  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], {})
  clients.push(client)

  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const keysRoute = createRoute({
    getParentRoute: () => auth,
    path: 'keys/',
    component: () => (
      <ApiKeysProvider>
        <ApiKeysTable />
      </ApiKeysProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([keysRoute])]),
    history: createMemoryHistory({ initialEntries: ['/keys/'] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText(keys.at(0)?.name ?? '')
}

/** Row scope keeps the two tokens' actions apart in one table. */
function rowFor(name: string): HTMLElement {
  const cell = screen.getByRole('cell', { name })
  const row = cell.closest('tr')
  if (!row) throw new Error(`no row for ${name}`)
  return row
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

it('keeps edit and delete off a marketplace token row while leaving the status switch usable', async () => {
  await renderKeysPage([regularKey, marketplaceKey])

  const marketplaceRow = rowFor(marketplaceKey.name)
  expect(
    within(marketplaceRow).queryByRole('button', { name: 'Edit' })
  ).toBeNull()
  expect(
    within(marketplaceRow).queryByRole('button', { name: 'Open menu' })
  ).toBeNull()
  expect(
    within(marketplaceRow).queryByRole('menuitem', { name: 'Delete' })
  ).toBeNull()
  // The API still honours enable/disable for marketplace tokens.
  expect(
    within(marketplaceRow).getByRole('button', { name: 'Disable' })
  ).toBeInTheDocument()

  // A regular token keeps every action it had before.
  const regularRow = rowFor(regularKey.name)
  expect(
    within(regularRow).getByRole('button', { name: 'Edit' })
  ).toBeInTheDocument()
  expect(
    within(regularRow).getByRole('button', { name: 'Open menu' })
  ).toBeInTheDocument()
})

it('links a marketplace token row to the order that minted it', async () => {
  await renderKeysPage([marketplaceKey])

  const marketplaceRow = rowFor(marketplaceKey.name)
  const orderLink = within(marketplaceRow)
    .getByLabelText('Managed by the marketplace order')
    .closest('a')
  // Orders moved into the wallet, so the deep link targets its My Orders tab
  // and keeps the order id for the highlight.
  expect(orderLink).toHaveAttribute('href', expect.stringContaining('/wallet'))
  expect(orderLink).toHaveAttribute(
    'href',
    expect.stringContaining('tab=orders')
  )
  expect(orderLink).toHaveAttribute('href', expect.stringContaining('order=42'))
})

it('does not open the edit drawer when the marketplace row status is toggled', async () => {
  const user = userEvent.setup()
  await renderKeysPage([marketplaceKey])
  const putSpy = vi.mocked(api.put)

  await user.click(screen.getByRole('button', { name: 'Disable' }))

  // Only the status-only update runs: no full token update payload follows.
  expect(putSpy).toHaveBeenCalledWith('/api/token/?status_only=true', {
    id: marketplaceKey.id,
    status: 2,
  })
  expect(putSpy).toHaveBeenCalledTimes(1)
})
