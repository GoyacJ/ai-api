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
import { beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { createChannelApi } from '../api'

vi.mock('@/lib/api', () => ({
  api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() },
}))

beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(api.get).mockResolvedValue({ data: { success: true, data: [] } })
  vi.mocked(api.post).mockResolvedValue({ data: { success: true } })
})

test('owned channel dialogs send reads and mutations to the current-user endpoints', async () => {
  const channels = createChannelApi('owned')
  await channels.getChannel(23)
  await channels.updateChannelStatus(23, 1)
  expect(api.get).toHaveBeenCalledWith('/api/user/marketplace/channel/23')
  expect(api.post).toHaveBeenCalledWith(
    '/api/user/marketplace/channel/23/status',
    { status: 1 },
    expect.any(Object)
  )
})

test('owned channel form choices use user endpoints for groups, plugins and prefills', async () => {
  const channels = createChannelApi('owned')
  await channels.getGroups()
  await channels.getTaskPluginOptions()
  await channels.getPrefillGroups('model')
  expect(api.get).toHaveBeenCalledWith('/api/user/marketplace/channel/groups')
  expect(api.get).toHaveBeenCalledWith(
    '/api/user/marketplace/channel/task_plugin_options'
  )
  expect(api.get).toHaveBeenCalledWith(
    '/api/user/marketplace/channel/prefill_group',
    {
      params: { type: 'model' },
    }
  )
})

test('administrator channel endpoints retain their existing paths', async () => {
  await createChannelApi().getChannel(23)
  expect(api.get).toHaveBeenCalledWith('/api/channel/23')
})

test('owned channel list and creation use the registered collection URL with a trailing slash', async () => {
  const channels = createChannelApi('owned')
  const params = { p: 1, page_size: 20 }
  const channel = {
    channel: { type: 1, name: 'owned', key: 'test-key', models: 'gpt-4o' },
    mode: 'single' as const,
  }
  await channels.getChannels(params)
  await channels.createChannel(channel)
  expect(api.get).toHaveBeenCalledWith('/api/user/marketplace/channel/', {
    params,
  })
  expect(api.post).toHaveBeenCalledWith(
    '/api/user/marketplace/channel/',
    channel,
    expect.any(Object)
  )
})
