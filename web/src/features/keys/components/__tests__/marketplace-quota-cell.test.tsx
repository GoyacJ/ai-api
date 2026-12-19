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
import { cleanup, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it } from 'vitest'

import { ApiKeyQuotaCell } from '../api-key-quota-cell'
import type { ApiKey } from '../../types'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

function renderCell(apiKey: ApiKey) {
  render(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell apiKey={apiKey} now={1000} />
    </I18nextProvider>
  )
}

function baseKey(overrides: Partial<ApiKey>): ApiKey {
  return {
    id: 1,
    name: 'market key',
    key: 'sk-***',
    status: 1,
    remain_quota: 0,
    used_quota: 0,
    unlimited_quota: true,
    expired_time: -1,
    created_time: 100,
    accessed_time: 100,
    group: 'mkt_1',
    auto_groups: null,
    cross_group_retry: false,
    model_limits_enabled: true,
    model_limits: 'gpt-4o',
    allow_ips: '',
    marketplace_token: true,
    marketplace_order_id: 7,
    ...overrides,
  } as ApiKey
}

afterEach(cleanup)

// A tokens order grants no amount, so rendering the wallet-style quota would show
// an "unlimited" key and hide what the buyer actually purchased. The cell must
// report the order's own unit instead.
it('renders remaining and total tokens for a token package', () => {
  renderCell(
    baseKey({
      marketplace_order: {
        order_id: 7,
        mode: 'tokens',
        total_tokens: 100000,
        remaining_tokens: 25000,
        used_tokens: 75000,
        duration_seconds: 0,
        served_seconds: 0,
        remaining_seconds: 0,
        status: 'active',
        expired_time: 0,
      },
    })
  )

  // formatNumber applies locale grouping, so the rendered label is "25,000".
  expect(screen.getByText('25,000')).toBeInTheDocument()
  expect(screen.getByText('/ 100,000')).toBeInTheDocument()
  expect(screen.getAllByText('Tokens').length).toBeGreaterThan(0)
})

// A time package is bounded by its validity period; its token counters are zero by
// design and must not be shown as an exhausted amount.
it('renders the remaining validity for a time package', () => {
  renderCell(
    baseKey({
      marketplace_order: {
        order_id: 8,
        mode: 'time',
        total_tokens: 0,
        remaining_tokens: 0,
        used_tokens: 0,
        duration_seconds: 86400,
        served_seconds: 43200,
        remaining_seconds: 43200,
        status: 'active',
        expired_time: 2000,
      },
    })
  )

  expect(screen.getByText('12 hours')).toBeInTheDocument()
  expect(screen.queryByText('0')).not.toBeInTheDocument()
})

// A legacy quota order keeps the wallet-style rendering: its amount is real.
it('keeps the amount rendering for a legacy quota order', () => {
  renderCell(
    baseKey({
      unlimited_quota: false,
      remain_quota: 500,
      used_quota: 500,
      marketplace_order: {
        order_id: 9,
        mode: 'quota',
        total_tokens: 0,
        remaining_tokens: 0,
        used_tokens: 0,
        duration_seconds: 0,
        served_seconds: 0,
        remaining_seconds: 0,
        status: 'active',
        expired_time: 2000,
      },
    })
  )

  // The legacy amount renderer keeps the wallet-style label (amount plus a
  // percentage), which is meaningful only for a real amount balance.
  expect(
    screen.getByRole('button', { name: /Remaining percentage/ })
  ).toBeInTheDocument()
})
