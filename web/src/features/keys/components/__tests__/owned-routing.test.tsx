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
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import type { PropsWithChildren } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { getTokenOwnedChannels } from '../../api'
import { useTokenOwnedChannels } from '../../hooks/use-token-owned-channels'
import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeyOwnedRouteCell } from '../api-key-owned-route-cell'
import { ApiKeysMutateDrawer } from '../api-keys-mutate-drawer'
import { ApiKeysProvider } from '../api-keys-provider'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []
const legacy = apiKeySchema.parse({
  id: 7,
  name: 'legacy key',
  key: 'masked',
  status: 1,
  remain_quota: 0,
  used_quota: 0,
  unlimited_quota: true,
  expired_time: -1,
  created_time: 1,
  accessed_time: 0,
  model_limits_enabled: false,
  route_scope: 'owned',
  owned_group: 'saved-group',
})

function createWrapper() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { default_use_auto_group: false })
  clients.push(client)
  function Wrapper(props: PropsWithChildren) {
    return (
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <ApiKeysProvider>{props.children}</ApiKeysProvider>
        </I18nextProvider>
      </QueryClientProvider>
    )
  }
  return Wrapper
}

async function renderDrawer(currentRow?: ApiKey) {
  render(
    <ApiKeysMutateDrawer
      open
      currentRow={currentRow}
      onOpenChange={() => undefined}
    />,
    { wrapper: createWrapper() }
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
  )
}

async function selectScope(name: 'My channels' | 'Platform channels') {
  await userEvent.click(
    screen.getByRole('combobox', { name: 'Routing source' })
  )
  await userEvent.click(await screen.findByRole('option', { name }))
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 11, username: 'owner', role: 100 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    switch (url) {
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: { default: { ratio: 1, desc: 'Default' } },
          },
        }
      case '/api/token/auto-groups':
        return { data: { success: true, data: { groups: [], max_count: 5 } } }
      case '/api/token/7':
        return { data: { success: true, data: legacy } }
      case '/api/status':
        return { data: { success: true, data: {} } }
      case '/api/user/channels/':
        return {
          data: {
            success: true,
            data: {
              items: [
                {
                  id: 41,
                  name: 'Ungrouped personal channel',
                  owner_user_id: 11,
                  resource_scope: 'personal',
                },
                {
                  id: 42,
                  name: 'Foreign channel',
                  owner_user_id: 22,
                  resource_scope: 'personal',
                },
                {
                  id: 43,
                  name: 'Platform channel',
                  owner_user_id: 11,
                  resource_scope: 'platform',
                },
              ],
              total: 3,
              page_size: 100,
            },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true } })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
})

it('requires a personal channel for new owned keys and submits the selected ID, not a group', async () => {
  await renderDrawer()
  fireEvent.change(screen.getByPlaceholderText('Enter a name'), {
    target: { value: 'single channel' },
  })
  await selectScope('My channels')
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Personal channel' })
    ).toHaveAttribute('aria-invalid', 'true')
  )
  expect(api.post).not.toHaveBeenCalled()

  const selector = screen.getByRole('combobox', { name: 'Personal channel' })
  await userEvent.click(selector)
  await userEvent.keyboard('{ArrowDown}{Enter}')
  expect(selector).toHaveValue('Ungrouped personal channel (#41)')
  expect(screen.queryByText('My group')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({
        route_scope: 'owned',
        owned_channel_id: 41,
        owned_group: '',
        group: '',
        auto_groups: [],
        cross_group_retry: false,
      })
    )
  )
  expect(
    vi
      .mocked(api.get)
      .mock.calls.some(([url]) => url.startsWith('/api/channel'))
  ).toBe(false)
})

it('preserves the saved legacy group on edit without offering any new group choices', async () => {
  await renderDrawer(legacy)
  expect(screen.getByText(/^Legacy group: saved-group/)).toBeVisible()
  expect(screen.queryByText('My group')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({
        id: 7,
        route_scope: 'owned',
        owned_group: 'saved-group',
        owned_channel_id: 0,
      })
    )
  )
})

it('migrates a legacy token to one channel and removes legacy group routing', async () => {
  await renderDrawer(legacy)
  const selector = screen.getByRole('combobox', { name: 'Personal channel' })
  await waitFor(() => expect(selector).toBeEnabled())
  await userEvent.click(selector)
  await userEvent.click(
    await screen.findByRole('option', {
      name: 'Ungrouped personal channel (#41)',
    })
  )
  expect(
    screen.queryByText('Legacy group: saved-group')
  ).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({ owned_channel_id: 41, owned_group: '' })
    )
  )
})

it('clears owned selection when switching to platform and requires a new choice on return', async () => {
  await renderDrawer(legacy)
  const selector = screen.getByRole('combobox', { name: 'Personal channel' })
  await waitFor(() => expect(selector).toBeEnabled())
  await userEvent.click(selector)
  await userEvent.click(
    await screen.findByRole('option', {
      name: 'Ungrouped personal channel (#41)',
    })
  )
  await selectScope('Platform channels')
  await selectScope('My channels')
  expect(
    screen.queryByText('Legacy group: saved-group')
  ).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Personal channel' })
    ).toHaveAttribute('aria-invalid', 'true')
  )
  expect(api.put).not.toHaveBeenCalled()
  await selectScope('Platform channels')
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({
        route_scope: 'platform',
        owned_channel_id: 0,
        owned_group: '',
      })
    )
  )
})

it('reads all personal-channel pages and applies legacy owner classification without needing groups', async () => {
  vi.mocked(api.get).mockImplementation(async (_url, config) => ({
    data: {
      success: true,
      data: {
        items:
          config?.params.p === 1
            ? [{ id: 51, name: 'Legacy personal', owner_user_id: 11 }]
            : [
                {
                  id: 52,
                  name: 'Ungrouped',
                  owner_user_id: 11,
                  resource_scope: 'personal',
                },
              ],
        total: 2,
        page_size: 1,
      },
    },
  }))
  expect(await getTokenOwnedChannels(11)).toEqual([
    { id: 51, name: 'Legacy personal' },
    { id: 52, name: 'Ungrouped' },
  ])
  expect(api.get).toHaveBeenCalledWith(
    '/api/user/channels/',
    expect.objectContaining({ params: { p: 2, size: 100 } })
  )
})

it('does not reuse another account channel cache when the authenticated owner changes', async () => {
  const wrapper = createWrapper()
  const { result } = renderHook(() => useTokenOwnedChannels(true), { wrapper })
  await waitFor(() =>
    expect(result.current.data).toEqual([
      { id: 41, name: 'Ungrouped personal channel' },
    ])
  )
  vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [{ id: 71, name: 'Second owner', owner_user_id: 22 }],
        total: 1,
        page_size: 100,
      },
    },
  })
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 22, username: 'second', role: 1 })
  )
  expect(result.current.data).toBeUndefined()
  await waitFor(() =>
    expect(result.current.data).toEqual([{ id: 71, name: 'Second owner' }])
  )
  act(() => useAuthStore.getState().auth.reset())
  expect(result.current.data).toBeUndefined()
})

it('shows personal channel names and preserves legacy group labels without exposing platform groups', async () => {
  render(
    <>
      <ApiKeyOwnedRouteCell apiKey={legacy} />
      <ApiKeyOwnedRouteCell
        apiKey={{ ...legacy, owned_channel_id: 41, owned_group: '' }}
      />
    </>,
    { wrapper: createWrapper() }
  )
  expect(screen.getByText(/^Legacy group: saved-group/)).toBeVisible()
  expect(await screen.findByText('Ungrouped personal channel')).toBeVisible()
  expect(screen.getByText('Channel #41')).toBeVisible()
})

it('keeps channel selection disabled during loading and shows an empty personal list', async () => {
  let resolveChannels: (value: { data: unknown }) => void = () => undefined
  const original = vi.mocked(api.get).getMockImplementation()
  if (!original) throw new Error('Missing API fixture')
  vi.mocked(api.get).mockImplementation((url, config) => {
    if (url === '/api/user/channels/') {
      return new Promise((resolve) => {
        resolveChannels = resolve
      })
    }
    return original(url, config)
  })
  await renderDrawer(legacy)
  expect(
    screen.getByRole('combobox', { name: 'Personal channel' })
  ).toBeDisabled()
  expect(screen.getByText('Loading...')).toBeVisible()
  act(() =>
    resolveChannels({
      data: { success: true, data: { items: [], total: 0, page_size: 100 } },
    })
  )
  expect(
    await screen.findByText(
      'No personal channels found. Create a personal channel first.'
    )
  ).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Personal channel' })
  ).toBeDisabled()
  expect(screen.getByText(/^Legacy group: saved-group/)).toBeVisible()
})

it('shows a retryable channel-list failure without discarding legacy routing', async () => {
  const original = vi.mocked(api.get).getMockImplementation()
  if (!original) throw new Error('Missing API fixture')
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/user/channels/') {
      return { data: { success: false, message: 'Unavailable' } }
    }
    return original(url, config)
  })
  await renderDrawer(legacy)
  expect(
    await screen.findByText('Unable to load personal channels')
  ).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Personal channel' })
  ).toBeDisabled()
  vi.mocked(api.get).mockImplementation(original)
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Personal channel' })
    ).toBeEnabled()
  )
  expect(screen.getByText(/^Legacy group: saved-group/)).toBeVisible()
})
