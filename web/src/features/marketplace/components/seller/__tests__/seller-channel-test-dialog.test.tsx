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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { SellerChannel } from '../../../types'
import { SellerChannelDeleteDialog } from '../seller-channel-delete-dialog'
import { SellerChannelsProvider } from '../seller-channels-provider'
import { SellerChannelsRowActions } from '../seller-channels-row-actions'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const channel: SellerChannel = {
  id: 7,
  name: 'Resale channel',
  type: 1,
  models: 'gpt-4o, gpt-4o-mini',
  group: 'default',
  status: 2,
  key_masked: 'sk-****',
  base_url: '',
  trust_level: 0,
  created_time: 0,
  listing_id: 0,
}

function RouterHarness(props: { channel: SellerChannel }) {
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return (
    <RouterContextProvider router={router}>
      <SellerChannelsProvider>
        <SellerChannelsRowActions row={{ original: props.channel }} />
        <SellerChannelDeleteDialog />
      </SellerChannelsProvider>
    </RouterContextProvider>
  )
}

function renderActions(row: SellerChannel = channel) {
  return render(
    <I18nextProvider i18n={i18n}>
      <RouterHarness channel={row} />
    </I18nextProvider>
  )
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('shows independent model outcomes and allows retrying only the failed model', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockImplementation(async (_url, _body, config) => {
      const model = config?.params?.model
      return {
        data:
          model === 'gpt-4o-mini'
            ? {
                success: true,
                data: {
                  success_all: false,
                  results: { 'gpt-4o-mini': 'upstream unavailable' },
                },
              }
            : {
                success: true,
                data: { success_all: true, results: { 'gpt-4o': 'ok' } },
              },
      }
    })
  renderActions()

  await user.click(screen.getByRole('button', { name: 'Test' }))
  expect(await screen.findByText('Resale channel')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Run test' }))

  expect(await screen.findByText('upstream unavailable')).toBeVisible()
  expect(screen.getByText('Testing 2 of 2 models')).toBeVisible()
  expect(screen.getByText('Success')).toBeVisible()
  expect(screen.getByText('Failed')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Retry failed models' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(3))
  expect(post.mock.calls[2]?.[2]?.params).toEqual({ model: 'gpt-4o-mini' })
  expect(
    await screen.findByText('Success', { selector: '[data-slot="badge"]' })
  ).toBeVisible()
  expect(screen.getByText('upstream unavailable')).toBeVisible()
  expect(screen.queryByText('sk-****')).not.toBeInTheDocument()
})

it('links an associated channel to listing management and explains the delete requirement', async () => {
  const user = userEvent.setup()
  renderActions({ ...channel, listing_id: 51 })

  const manageRowAction = screen.getByRole('button', { name: 'Manage listing' })
  expect(manageRowAction).toHaveAttribute('href', '/wallet?tab=listings')

  await user.click(screen.getByRole('button', { name: 'Delete' }))
  expect(
    await screen.findByText('Remove the listing before deleting this channel.')
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Manage listing' })
  ).toHaveAttribute('href', '/wallet?tab=listings')
})

it('tests an individual model and displays progress while it is in flight', async () => {
  const user = userEvent.setup()
  let resolveTest: ((value: { data: unknown }) => void) | undefined
  const post = vi.spyOn(api, 'post').mockImplementation(
    () =>
      new Promise((resolve) => {
        resolveTest = resolve
      })
  )
  renderActions()

  await user.click(screen.getByRole('button', { name: 'Test' }))
  await user.click(screen.getByRole('button', { name: 'Test model gpt-4o' }))

  expect(post).toHaveBeenCalledWith(
    '/api/user/marketplace/channels/7/test',
    undefined,
    { params: { model: 'gpt-4o' } }
  )
  expect(screen.getByText('Testing 0 of 2 models')).toBeVisible()
  expect(
    screen.getByText('Pending', { selector: '[data-slot="badge"]' })
  ).toBeVisible()

  resolveTest?.({
    data: {
      success: true,
      data: { success_all: true, results: { 'gpt-4o': 'ok' } },
    },
  })
  expect(await screen.findByText('Testing 1 of 2 models')).toBeVisible()
  expect(screen.getByText('Not tested')).toBeVisible()
})
