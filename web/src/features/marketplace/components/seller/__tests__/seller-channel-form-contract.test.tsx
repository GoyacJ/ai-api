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
import { useEffect } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SellerChannelMutateDrawer } from '../seller-channel-mutate-drawer'
import {
  SellerChannelsProvider,
  useSellerChannels,
} from '../seller-channels-provider'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const CHANNEL_TYPE_OPTIONS = [
  { value: 1, label: 'OpenAI' },
  { value: 14, label: 'Anthropic' },
]

const clients: QueryClient[] = []

/** Opens the drawer in create mode as soon as it mounts. */
function DrawerHarness() {
  const { setOpen, setCurrentRow } = useSellerChannels()
  useEffect(() => {
    setCurrentRow(null)
    setOpen('create')
  }, [setCurrentRow, setOpen])
  return (
    <SellerChannelMutateDrawer
      open
      onOpenChange={() => undefined}
      allowedChannelTypes={CHANNEL_TYPE_OPTIONS}
      modelOptions={['gpt-4o']}
    />
  )
}

function renderWithClient(client: QueryClient) {
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SellerChannelsProvider>
          <DrawerHarness />
        </SellerChannelsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

function renderDrawer() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { marketplace_enabled: true })
  renderWithClient(client)
}

/**
 * The drawer opens on the shared provider picker, exactly like the
 * administrator channel drawer; the create contract is only reachable after a
 * provider has been chosen.
 */
async function selectProvider(user: ReturnType<typeof userEvent.setup>) {
  await screen.findByRole('dialog')
  await user.click(
    await screen.findByRole('option', { name: 'OpenAI Built-in #1' })
  )
}

const baseChannel = {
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

/** Records the request body the seller drawer sends. */
function captureSellerChannelCalls() {
  const calls: Array<{ url: string; data: unknown }> = []
  vi.spyOn(api, 'post').mockImplementation(async (url, data) => {
    calls.push({ url, data })
    return { data: { success: true, data: baseChannel } }
  })
  vi.spyOn(api, 'put').mockImplementation(async (url, data) => {
    calls.push({ url, data })
    return { data: { success: true, data: baseChannel } }
  })
  return calls
}

beforeEach(() => {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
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

it('does not offer any control the seller channel API rejects', async () => {
  const user = userEvent.setup()
  renderDrawer()
  await screen.findByRole('dialog')

  // Fields the seller API refuses (D9) or never accepts must not be editable,
  // on the provider step or in the configuration step.
  const forbidden = [
    'Base URL',
    'Groups',
    'Model Mapping',
    'Parameter Override',
    'Header Override',
    'Status Code Mapping',
    'Add Mode',
    'Multi-Key Strategy',
    'Key Update Mode',
    'Enabled',
    'Priority',
    'Weight',
    'Tag',
    'Remark',
  ]
  for (const label of forbidden) {
    expect(screen.queryByLabelText(new RegExp(`^${label}`))).toBeNull()
  }
  await selectProvider(user)
  for (const label of forbidden) {
    expect(screen.queryByLabelText(new RegExp(`^${label}`))).toBeNull()
  }

  // The fields the API does accept stay present, and models stay required so a
  // listing can still pass the per-model connectivity test before publishing.
  expect(await screen.findByLabelText('Name *')).toBeInTheDocument()
  expect(screen.getByLabelText('API Key *')).toBeInTheDocument()
  expect(screen.getByLabelText('Models *')).toBeInTheDocument()
  // The provider picker itself never offers the admin-only task plugin source.
  expect(screen.queryByRole('tab', { name: 'Plugins' })).toBeNull()
  expect(screen.queryByLabelText('Task plugin *')).toBeNull()
})

it('surfaces field errors and focuses the first invalid control on submit', async () => {
  const user = userEvent.setup()
  const calls = captureSellerChannelCalls()
  renderDrawer()
  await selectProvider(user)

  // The provider step prefills the name, so the key and models are still empty.
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))

  expect(await screen.findByText('Please enter the channel key')).toBeVisible()
  expect(
    screen.getByText('Please select at least one model')
  ).toBeInTheDocument()
  expect(screen.getByLabelText('API Key *')).toHaveFocus()
  expect(screen.getByLabelText('API Key *')).toHaveAttribute(
    'aria-invalid',
    'true'
  )
  expect(calls).toHaveLength(0)
})

it('submits only type, key, models and name when creating a channel', async () => {
  const user = userEvent.setup()
  const calls = captureSellerChannelCalls()
  renderDrawer()
  await selectProvider(user)

  // Same prefill the admin drawer applies: the provider name seeds the field.
  const name = screen.getByLabelText('Name *')
  expect(name).toHaveValue('OpenAI')
  await user.clear(name)
  await user.type(name, 'Resale channel')
  await user.type(screen.getByLabelText('API Key *'), 'sk-test')
  await user.click(screen.getByLabelText('Models *'))
  await user.click(await screen.findByRole('option', { name: 'gpt-4o' }))
  // Base UI keeps the sheet footer inert until the combobox popup closes.
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))

  await waitFor(() => expect(calls).toHaveLength(1))
  expect(calls[0].url).toBe('/api/user/marketplace/channels')
  // The seller API accepts exactly these four fields; anything else is a 400.
  expect(calls[0].data).toEqual({
    type: 1,
    key: 'sk-test',
    models: 'gpt-4o',
    name: 'Resale channel',
  })
  expect(Object.keys(calls[0].data as object).sort()).toEqual([
    'key',
    'models',
    'name',
    'type',
  ])
})
