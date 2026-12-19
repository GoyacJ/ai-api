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
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { SellerChannel } from '../../../types'
import { SellerChannelsProvider } from '../seller-channels-provider'
import { SellerChannelsTable } from '../seller-channels-table'

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  Link: (props: React.ComponentProps<'a'>) => <a {...props} />,
}))

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const channels: SellerChannel[] = [
  {
    id: 10,
    type: 1,
    name: 'Unlisted enabled',
    models: 'gpt-4o',
    group: 'default',
    status: 1,
    key_masked: 'sk-one',
    base_url: '',
    trust_level: 1,
    created_time: 100,
    listing_id: 0,
  },
  {
    id: 11,
    type: 43,
    name: 'Listed disabled',
    models: 'deepseek-chat',
    group: 'default',
    status: 2,
    key_masked: 'sk-two',
    base_url: '',
    trust_level: 2,
    created_time: 200,
    listing_id: 45,
  },
  {
    id: 12,
    type: 14,
    name: 'Unlisted auto-disabled',
    models: 'claude-3',
    group: 'default',
    status: 3,
    key_masked: 'sk-three',
    base_url: '',
    trust_level: 2,
    created_time: 300,
    listing_id: 0,
  },
]

const clients: QueryClient[] = []

function renderTable() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  client.setQueryData(['status'], { marketplace_enabled: true })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SellerChannelsProvider>
          <SellerChannelsTable />
        </SellerChannelsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(() => {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/marketplace/channels') {
      return { data: { success: true, data: channels } }
    }
    return { data: { success: true, data: [] } }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
})

it('filters channels locally by status', async () => {
  const user = userEvent.setup()
  renderTable()

  expect(await screen.findByText('Unlisted enabled')).toBeVisible()
  expect(screen.getByText('Listed disabled')).toBeVisible()
  expect(screen.getByText('Unlisted auto-disabled')).toBeVisible()

  const statusFilter = screen
    .getAllByRole('button', { name: /Status/ })
    .find((button) => button.getAttribute('data-slot') === 'popover-trigger')
  expect(statusFilter).toBeDefined()
  await user.click(statusFilter as HTMLElement)
  await user.click(await screen.findByRole('option', { name: 'Disabled' }))

  expect(screen.getByText('Listed disabled')).toBeVisible()
  expect(screen.queryByText('Unlisted enabled')).not.toBeInTheDocument()
  expect(screen.queryByText('Unlisted auto-disabled')).not.toBeInTheDocument()
})

it('filters channels locally by listing relationship', async () => {
  const user = userEvent.setup()
  renderTable()
  expect(await screen.findByText('Listed disabled')).toBeVisible()

  const listingFilter = screen
    .getAllByRole('button', { name: /Listing relationship/ })
    .find((button) => button.getAttribute('data-slot') === 'popover-trigger')
  expect(listingFilter).toBeDefined()
  await user.click(listingFilter as HTMLElement)
  const noListingOption = await screen.findByText('No listing')
  await user.click(noListingOption)

  expect(screen.getByText('Unlisted enabled')).toBeVisible()
  expect(screen.getByText('Unlisted auto-disabled')).toBeVisible()
  expect(screen.queryByText('Listed disabled')).not.toBeInTheDocument()
})

it('shows channel type and upstream trust from the seller response', async () => {
  renderTable()

  const name = await screen.findByText('Unlisted enabled')
  const row = name.closest('tr')
  expect(row).not.toBeNull()
  expect(within(row as HTMLElement).getByText('OpenAI')).toBeVisible()
  expect(within(row as HTMLElement).getByText('Official')).toBeVisible()
  expect(screen.getAllByText('Custom')).toHaveLength(2)
})

it('tests selected channels and does not make listed channels selectable', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    expect(url).toMatch(/\/api\/user\/marketplace\/channels\/(10|12)\/test$/)
    return {
      data: {
        success: true,
        data: { success_all: true, results: { model: 'ok' } },
      },
    }
  })
  renderTable()

  const selectableRows = await screen.findAllByRole('checkbox', {
    name: 'Select row',
  })
  expect(selectableRows).toHaveLength(2)
  await user.click(selectableRows[0])
  await user.click(selectableRows[1])
  await user.click(
    screen.getByRole('button', { name: 'Test selected channels' })
  )
  await user.click(screen.getByRole('button', { name: 'Run tests' }))

  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(await screen.findByText('2 passed, 0 failed')).toBeVisible()
  expect(post.mock.calls.map((call) => call[0])).toEqual([
    '/api/user/marketplace/channels/10/test',
    '/api/user/marketplace/channels/12/test',
  ])
})

it('hides mobile select-all when every channel already has a listing', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/marketplace/channels') {
      return { data: { success: true, data: [channels[1]] } }
    }
    return { data: { success: true, data: [] } }
  })
  renderTable()

  expect(await screen.findByText('Listed disabled')).toBeVisible()
  expect(screen.queryByText('Select all')).not.toBeInTheDocument()
  expect(screen.queryByRole('checkbox', { name: 'Select row' })).not.toBeInTheDocument()
})

it('deletes only selected channels without listings after confirmation', async () => {
  const user = userEvent.setup()
  const remove = vi.spyOn(api, 'delete').mockResolvedValue({
    data: { success: true, data: { id: 10 } },
  })
  renderTable()

  const selectableRows = await screen.findAllByRole('checkbox', {
    name: 'Select row',
  })
  await user.click(selectableRows[0])
  await user.click(
    screen.getByRole('button', { name: 'Delete selected channels' })
  )

  const confirmation = screen.getByRole('alertdialog')
  expect(within(confirmation).getByText('Unlisted enabled')).toBeVisible()
  expect(
    within(confirmation).queryByText('Listed disabled')
  ).not.toBeInTheDocument()
  await user.click(
    within(confirmation).getByRole('button', {
      name: 'Delete selected channels',
    })
  )

  await waitFor(() =>
    expect(remove).toHaveBeenCalledWith('/api/user/marketplace/channels/10')
  )
  expect(remove).toHaveBeenCalledTimes(1)
})
