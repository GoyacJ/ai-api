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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ChannelManagementProvider } from '../../channel-management'
import { Channels } from '../../index'
import type { Channel } from '../../types'
import { ChannelsProvider } from '../channels-provider'
import { ChannelsTable } from '../channels-table'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function channel(name: string): Channel {
  return {
    id: 3,
    type: 1,
    key: '',
    status: 1,
    name,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    other: '',
    balance: 0,
    balance_updated_time: 0,
    models: 'gpt-4o',
    group: 'vip',
    used_quota: 0,
    other_info: '',
    remark: '',
    max_input_tokens: 0,
    channel_info: {
      is_multi_key: false,
      multi_key_size: 0,
      multi_key_polling_index: 0,
      multi_key_mode: 'random',
    },
    settings: '{}',
  }
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

async function renderChannelsPage(
  searchGate: () => Promise<void>,
  owned = false,
  fullPage = false
) {
  const prefix = owned ? '/api/user/marketplace/channel' : '/api/channel'
  useAuthStore
    .getState()
    .auth.setUser({ id: 9, username: 'channel-owner', role: 1 })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === `${prefix}/search`) {
      await searchGate()
      return {
        data: {
          success: true,
          data: { items: [channel('prod')], total: 1, type_counts: {} },
        },
      }
    }
    if (
      url.endsWith('/models') ||
      url.endsWith('/task_plugin_options') ||
      url.endsWith('/prefill_group')
    ) {
      return { data: { success: true, data: [] } }
    }
    if (url.endsWith('/ops') || url.endsWith('/default_base_urls')) {
      return { data: { success: true, data: {} } }
    }
    return { data: { success: true, data: ['vip'] } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const channelsRoute = createRoute({
    getParentRoute: () => auth,
    path: owned ? 'marketplace/my/channels' : 'channels/',
    component: () =>
      fullPage ? (
        <Channels owned={owned} />
      ) : (
        <ChannelManagementProvider owned={owned}>
          <ChannelsProvider>
            <ChannelsTable />
          </ChannelsProvider>
        </ChannelManagementProvider>
      ),
  })
  const initialEntry = `${
    owned ? '/marketplace/my/channels' : '/channels/'
  }?filter=prod&group=%5B%22vip%22%5D&status=%5B%22enabled%22%5D&model=gpt-4o`
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([channelsRoute])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  expect((await screen.findAllByText('prod')).length).toBeGreaterThan(0)
  return get
}

it('refetches the channel list with the current filters and marks Refresh busy while it runs', async () => {
  let gate = Promise.resolve()
  const get = await renderChannelsPage(() => gate)
  const searchCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/channel/search')
  const refresh = screen.getByRole('button', { name: 'Refresh' })
  expect(searchCalls()).toHaveLength(1)
  expect(refresh).toHaveAttribute('aria-busy', 'false')

  let release!: () => void
  gate = new Promise((resolve) => {
    release = resolve
  })
  await userEvent.click(refresh)

  await waitFor(() => expect(searchCalls()).toHaveLength(2))
  expect(searchCalls()[1][1]?.params).toEqual(searchCalls()[0][1]?.params)
  expect(refresh).toHaveAttribute('aria-busy', 'true')
  release()
  await waitFor(() => expect(refresh).toHaveAttribute('aria-busy', 'false'))
})

it('My Channels uses the shared list with filters and the current-user API', async () => {
  const get = await renderChannelsPage(() => Promise.resolve(), true)
  const calls = get.mock.calls.filter(
    ([url]) => url === '/api/user/marketplace/channel/search'
  )
  expect(calls).toHaveLength(1)
  expect(calls[0][1]?.params).toMatchObject({
    keyword: 'prod',
    model: 'gpt-4o',
    group: 'vip',
    status: 'enabled',
  })
  expect(
    get.mock.calls
      .filter(([url]) => url.startsWith('/api/channel'))
      .map(([url]) => url)
  ).toEqual([])
  await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() =>
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/user/marketplace/channel/search'
      )
    ).toHaveLength(2)
  )
})
it('My Channels offers the marketplace listing entry and administrator Channels does not', async () => {
  // The plan requires a direct create/manage entry from My Channels. The listing id
  // only exists on the owned-channel payload, so the entry must be driven by that
  // field rather than shown to administrators, whose list never carries one.
  await renderChannelsPage(() => Promise.resolve(), true)
  const entry = await screen.findByLabelText('Create listing')
  expect(entry).toHaveAttribute('href', '/wallet?tab=listings')

  cleanup()
  await renderChannelsPage(() => Promise.resolve(), false)
  await screen.findByText('prod')
  expect(screen.queryByLabelText('Create listing')).not.toBeInTheDocument()
  expect(screen.queryByLabelText('Manage listing')).not.toBeInTheDocument()
})
it('a normal user can open the administrator channel creation drawer from My Channels', async () => {
  const get = await renderChannelsPage(() => Promise.resolve(), true, true)
  expect(screen.getByText('My Channels')).toBeVisible()
  const add = screen.getByRole('button', { name: /Create Channel/i })
  expect(add).toBeEnabled()
  await userEvent.click(add)
  expect(
    await screen.findByRole('option', { name: /OpenAI.*#1$/ })
  ).toBeVisible()
  await userEvent.click(screen.getByRole('option', { name: /OpenAI.*#1$/ }))
  expect(await screen.findByRole('textbox', { name: /^Name/ })).toBeVisible()
  expect(
    get.mock.calls.some(
      ([url]) => url === '/api/user/marketplace/channel/task_plugin_options'
    )
  ).toBe(true)
  expect(
    get.mock.calls
      .filter(([url]) => url.startsWith('/api/channel'))
      .map(([url]) => url)
  ).toEqual([])
})
