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
import { useEffect } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { SellerChannel } from '../../../types'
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

const ALLOWED_TYPES = [
  { value: 1, label: 'OpenAI' },
  { value: 43, label: 'DeepSeek' },
]

const clients: QueryClient[] = []

/** Seller-side channel row as the list endpoint returns it. */
const existingChannel: SellerChannel = {
  id: 7,
  name: 'Existing channel',
  type: 1,
  models: 'gpt-4o',
  group: 'default',
  status: 2,
  key_masked: 'sk-****',
  base_url: '',
  trust_level: 0,
  created_time: 0,
  listing_id: 0,
}

function Harness(props: { channel: SellerChannel | null }) {
  const { setOpen, setCurrentRow } = useSellerChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
    setOpen(props.channel ? 'update' : 'create')
  }, [props.channel, setCurrentRow, setOpen])
  return (
    <SellerChannelMutateDrawer
      open
      onOpenChange={() => undefined}
      allowedChannelTypes={ALLOWED_TYPES}
      modelOptions={['gpt-4o']}
    />
  )
}

function renderDrawer(channel: SellerChannel | null = null) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { marketplace_enabled: true })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SellerChannelsProvider>
          <Harness channel={channel} />
        </SellerChannelsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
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

it('opens on the provider picker and only offers the operator-allowed types', async () => {
  renderDrawer()

  const picker = await screen.findByRole('combobox', {
    name: 'Search providers, plugins, or type numbers',
  })
  expect(picker).toBeVisible()
  expect(
    screen.getByRole('option', { name: 'OpenAI Built-in #1' })
  ).toBeVisible()
  expect(
    screen.getByRole('option', { name: 'DeepSeek Built-in #43' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'Anthropic Built-in #14' })
  ).not.toBeInTheDocument()
  // Sellers have no plugin binding, so the plugin source and the numeric
  // escape hatch into an unlisted type are unavailable.
  expect(screen.queryByRole('tab', { name: 'Plugins' })).not.toBeInTheDocument()
  expect(
    screen.queryByRole('tab', { name: 'Gateways' })
  ).not.toBeInTheDocument()
  expect(screen.queryByLabelText('Name *')).not.toBeInTheDocument()
})

it('shows the configuration section only after a provider is chosen', async () => {
  const user = userEvent.setup()
  renderDrawer()

  await user.click(
    await screen.findByRole('option', { name: 'DeepSeek Built-in #43' })
  )

  expect(await screen.findByLabelText('Name *')).toHaveValue('DeepSeek')
  expect(screen.getByLabelText('API Key *')).toBeInTheDocument()
  expect(screen.getByLabelText('Models *')).toBeInTheDocument()
  expect(
    screen.queryByRole('combobox', { name: /Search providers/ })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Change provider' })).toBeVisible()
})

it('returns to the picker from Change provider and preserves the draft on cancel', async () => {
  const user = userEvent.setup()
  renderDrawer()

  await user.click(
    await screen.findByRole('option', { name: 'OpenAI Built-in #1' })
  )
  await user.clear(await screen.findByLabelText('Name *'))
  await user.type(screen.getByLabelText('Name *'), 'My resale channel')
  await user.type(screen.getByLabelText('API Key *'), 'sk-draft')

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  expect(
    screen.getByRole('combobox', { name: /Search providers/ })
  ).toBeVisible()
  expect(
    screen.getByRole('option', { name: 'OpenAI Built-in #1' })
  ).toHaveAttribute('aria-current', 'true')

  // The footer Cancel leaves the picker without discarding the draft.
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.getByLabelText('Name *')).toHaveValue('My resale channel')
  expect(screen.getByLabelText('API Key *')).toHaveValue('sk-draft')
  expect(screen.getByRole('button', { name: 'Change provider' })).toHaveFocus()
})

it('keeps an editing channel on its fixed type without offering the picker', async () => {
  const user = userEvent.setup()
  renderDrawer(existingChannel)

  expect(await screen.findByLabelText('Name *')).toHaveValue('Existing channel')
  expect(
    screen.queryByRole('combobox', { name: /Search providers/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Change provider' })
  ).not.toBeInTheDocument()

  const typeControl = screen.getByLabelText('Channel type *')
  expect(typeControl).toBeDisabled()
  expect(
    screen.getByText('The channel type cannot be changed after creation.')
  ).toBeVisible()
  await user.click(typeControl)
  expect(screen.queryByRole('option')).not.toBeInTheDocument()
})
