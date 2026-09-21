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
  'marketplace_setting.fee_rate': 0.1,
  'marketplace_setting.allowed_channel_types': [1, 14],
  'marketplace_setting.pause_refund_after_seconds': 86400,
  'marketplace_setting.max_listings_per_seller': 10,
  'marketplace_setting.max_package_duration_seconds': 7776000,
  'marketplace_setting.max_package_quota': 500000000000,
  'marketplace_setting.custom_enabled': false,
  'marketplace_setting.custom_hold_seconds': 604800,
  'marketplace_setting.custom_require_review': true,
  'marketplace_setting.custom_seller_min_account_age_seconds': 604800,
  'marketplace_setting.custom_probe_interval_seconds': 3600,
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

it('exposes every marketplace option key the backend reads', async () => {
  const user = userEvent.setup()
  renderSection()
  // Phase-one fields stay editable...
  expect(
    screen.getByRole('switch', { name: 'Enable the token marketplace' })
  ).toBeEnabled()
  expect(screen.getByLabelText('Platform fee rate')).toBeEnabled()
  expect(screen.getByLabelText('Max listings per seller')).toBeEnabled()
  expect(screen.getByLabelText('Allowed channel types')).toBeEnabled()

  // ...while the phase-two block is collapsed by default and its controls are
  // visibly disabled once opened, so an operator cannot mistake them for live.
  const phaseTwo = screen.getByRole('button', {
    name: 'Phase two settings (not yet enforced)',
  })
  expect(phaseTwo).toHaveAttribute('aria-expanded', 'false')
  await user.click(phaseTwo)
  expect(
    screen.getByText(
      'These values are stored but nothing reads them yet. They take effect when the phase-two custom-channel flow ships.'
    )
  ).toBeInTheDocument()
  // Base UI reports switch disablement through aria-disabled.
  expect(
    screen.getByRole('switch', { name: 'Enable custom channels' })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(
    screen.getByRole('switch', {
      name: 'Require review for custom channels',
    })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByLabelText('Custom hold (seconds)')).toBeDisabled()
  expect(
    screen.getByLabelText('Custom probe interval (seconds)')
  ).toBeDisabled()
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

it('does not call the option API when nothing changed', async () => {
  const user = userEvent.setup()
  renderSection()
  await user.click(
    screen.getByRole('button', { name: 'Save marketplace settings' })
  )
  await waitFor(() => expect(putCalls).toHaveLength(0))
})

it('serializes the allowed channel types as a JSON array', async () => {
  const user = userEvent.setup()
  renderSection()

  await user.click(screen.getByLabelText('Allowed channel types'))
  await user.click(await screen.findByRole('option', { name: 'OpenAI' }))
  await user.keyboard('{Escape}')
  await user.click(
    screen.getByRole('button', { name: 'Save marketplace settings' })
  )

  await waitFor(() => expect(putCalls).toHaveLength(1))
  expect(putCalls[0].key).toBe('marketplace_setting.allowed_channel_types')
  expect(JSON.parse(String(putCalls[0].value))).toEqual([14])
})
