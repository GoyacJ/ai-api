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
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { MarketplaceSettingsSection } from '../marketplace-settings-section'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const clients: QueryClient[] = []

const DEFAULTS = {
  'marketplace_setting.enabled': false,
  'marketplace_setting.purchases_enabled': true,
  'marketplace_setting.fee_rate': 0.1,
  'marketplace_setting.pause_refund_after_seconds': 86400,
  'marketplace_setting.max_listings_per_seller': 10,
  'marketplace_setting.max_package_duration_seconds': 7776000,
  'marketplace_setting.max_package_quota': 500000000000,
  'marketplace_setting.max_package_tokens': 10000000000,
  'marketplace_setting.max_package_requests_per_minute': 6000,
  'marketplace_setting.max_package_max_concurrency': 1000,
  'marketplace_setting.custom_enabled': false,
  'marketplace_setting.custom_hold_seconds': 604800,
  'marketplace_setting.custom_require_review': true,
  'marketplace_setting.custom_seller_require_email': true,
  'marketplace_setting.custom_seller_min_account_age_seconds': 604800,
  'marketplace_setting.custom_probe_interval_seconds': 3600,
  'marketplace_setting.custom_channel_usage_deviation_threshold': 0.5,
  'marketplace_setting.custom_channel_qps_limit': 0,
  'marketplace_setting.custom_channel_concurrency_limit': 0,
  'marketplace_setting.custom_channel_daily_request_alert': 0,
}

/**
 * The section renders its save action into the settings page's action slot, so
 * the harness supplies the same container the real page does.
 */
function SectionFixture() {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <MarketplaceSettingsSection defaultValues={DEFAULTS} />
      <div ref={setActions} />
    </SettingsPageProvider>
  )
}

function renderSection() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SectionFixture />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

const putCalls: Array<{ key: string; value: unknown }> = []

beforeEach(() => {
  putCalls.length = 0
  vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
    const request = body as { key: string; value: unknown }
    putCalls.push(request)
    return { data: { success: true } }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
})

it('allows configuring active custom upstream marketplace settings', async () => {
  const user = userEvent.setup()
  renderSection()
  expect(
    screen.getByRole('switch', { name: 'Enable the token marketplace' })
  ).toBeEnabled()
  expect(screen.getByLabelText('Platform fee rate')).toBeEnabled()
  expect(screen.getByLabelText('Max listings per seller')).toBeEnabled()
  expect(screen.getByLabelText('Max package tokens')).toBeEnabled()
  expect(screen.getByLabelText('Max requests per minute')).toBeEnabled()
  expect(screen.getByLabelText('Max concurrency')).toBeEnabled()

  const customSettingsButton = screen.getByRole('button', {
    name: 'Custom upstream settings',
  })
  expect(customSettingsButton).toHaveAttribute('aria-expanded', 'false')
  await user.click(customSettingsButton)
  const customChannelsSwitch = screen.getByRole('switch', {
    name: 'Enable custom channels',
  })
  expect(customChannelsSwitch).toBeEnabled()
  expect(
    screen.getByRole('switch', { name: 'Require review for custom channels' })
  ).toBeEnabled()
  expect(
    screen.getByRole('switch', {
      name: 'Require email binding for custom sellers',
    })
  ).toBeEnabled()
  expect(screen.getByLabelText('Custom hold (seconds)')).toBeEnabled()
  expect(
    screen.getByLabelText('Minimum seller account age (seconds)')
  ).toBeEnabled()
  expect(
    screen.getByLabelText('Custom probe interval (seconds)')
  ).toBeEnabled()
  expect(screen.getByLabelText('Usage deviation threshold')).toBeEnabled()
  expect(screen.getByLabelText('Custom channel QPS limit')).toBeEnabled()
  expect(
    screen.getByLabelText('Custom channel concurrency limit')
  ).toBeEnabled()
  expect(
    screen.getByLabelText('Custom channel daily request alert')
  ).toBeEnabled()

  await user.click(customChannelsSwitch)
  await user.click(
    screen.getByRole('button', { name: 'Save marketplace settings' })
  )

  await waitFor(() => expect(putCalls).toHaveLength(1))
  expect(putCalls[0]).toEqual({
    key: 'marketplace_setting.custom_enabled',
    value: true,
  })
  expect(vi.mocked(api.put).mock.calls[0][0]).toBe('/api/option/')
})

it('writes only the changed option, under its marketplace_setting key', async () => {
  const user = userEvent.setup()
  renderSection()

  const fee = screen.getByLabelText('Platform fee rate')
  await user.clear(fee)
  await user.type(fee, '0.25')
  await user.click(
    screen.getByRole('button', { name: 'Save marketplace settings' })
  )

  await waitFor(() => expect(putCalls).toHaveLength(1))
  expect(putCalls[0]).toEqual({
    key: 'marketplace_setting.fee_rate',
    value: 0.25,
  })
  expect(vi.mocked(api.put).mock.calls[0][0]).toBe('/api/option/')
})

it('pauses new purchases without changing the marketplace-wide switch', async () => {
  const user = userEvent.setup()
  renderSection()

  const marketplaceSwitch = screen.getByRole('switch', {
    name: 'Enable the token marketplace',
  })
  const purchasesSwitch = screen.getByRole('switch', {
    name: 'Allow new marketplace purchases',
  })
  expect(marketplaceSwitch).not.toBeChecked()
  expect(purchasesSwitch).toBeChecked()

  await user.click(purchasesSwitch)
  await user.click(
    screen.getByRole('button', { name: 'Save marketplace settings' })
  )

  await waitFor(() => expect(putCalls).toHaveLength(1))
  expect(putCalls[0]).toEqual({
    key: 'marketplace_setting.purchases_enabled',
    value: false,
  })
})

it('does not call the option API when nothing changed', async () => {
  const user = userEvent.setup()
  renderSection()
  await user.click(
    screen.getByRole('button', { name: 'Save marketplace settings' })
  )
  await waitFor(() => expect(putCalls).toHaveLength(0))
})

it('no longer offers a channel type restriction', async () => {
  renderSection()

  expect(screen.queryByLabelText('Allowed channel types')).toBeNull()
})
