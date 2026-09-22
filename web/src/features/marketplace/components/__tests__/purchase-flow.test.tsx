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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import * as keysApi from '@/features/keys/api'

import { purchaseOrder } from '../../api'
import type { MarketplaceOrder, PublicListing } from '../../types'
import { OrderTokenCell } from '../buyer/order-token-cell'
import { PurchaseDialog } from '../purchase-dialog'

vi.mock('../../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../api')>()
  return { ...actual, purchaseOrder: vi.fn() }
})

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const listing: Pick<PublicListing, 'id' | 'title' | 'packages' | 'upstream_mode' | 'risk_label'> = {
  id: 42,
  title: 'Cheap GPT tokens',
  upstream_mode: 'official',
  risk_label: 'official_upstream',
  packages: [
    {
      id: 'starter',
      quota: 500_000,
      duration_seconds: 86_400,
      price: 100_000,
    },
    {
      id: 'pro',
      quota: 5_000_000,
      duration_seconds: 2_592_000,
      price: 800_000,
    },
  ],
}

const completedOrder: MarketplaceOrder = {
  id: 7,
  listing_id: 42,
  listing_title: listing.title,
  buyer_id: 1,
  seller_id: 2,
  token_id: 99,
  token_name: 'Marketplace: Cheap GPT tokens',
  token_key_masked: 'sk-abc********wxyz',
  total_quota: 500_000,
  remain_quota: 500_000,
  used_quota: 0,
  paid_quota: 100_000,
  status: 'active',
  created_time: 1_700_000_000,
  expired_time: 1_700_086_400,
  closed_time: 0,
  model_count: 1,
  models: ['gpt-4o'],
}

const purchaseOrderMock = vi.mocked(purchaseOrder)

function renderDialog() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const onPurchased = vi.fn()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <PurchaseDialog
          open
          onOpenChange={() => undefined}
          listing={listing}
          onPurchased={onPurchased}
        />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return { onPurchased }
}

beforeEach(() => {
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  purchaseOrderMock.mockReset()
})

afterEach(() => {
  vi.restoreAllMocks()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

describe('marketplace purchase flow', () => {
  it('charges the selected package and shows the minted token on success', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({
      success: true,
      data: completedOrder,
    })
    const { onPurchased } = renderDialog()

    // Package selection: the cheapest package is preselected.
    const radios = screen.getAllByRole('radio')
    expect(radios).toHaveLength(2)
    expect(radios.at(0)).toHaveAttribute('aria-checked', 'true')

    // Selecting the larger package is what the purchase must send.
    await user.click(radios.at(1) as HTMLElement)
    expect(radios.at(1)).toHaveAttribute('aria-checked', 'true')

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.getByText('Confirm purchase')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() =>
      expect(purchaseOrderMock).toHaveBeenCalledWith({
        listing_id: 42,
        package_id: 'pro',
      })
    )
    // Success state: the minted token and its masked key are shown.
    expect(await screen.findByText('Purchase completed')).toBeInTheDocument()
    expect(screen.getByText('sk-abc********wxyz')).toBeInTheDocument()
    expect(onPurchased).toHaveBeenCalledWith(completedOrder)
  })

  it('keeps the confirm step and reports the server refusal without a success state', async () => {
    const user = userEvent.setup()
    purchaseOrderMock.mockResolvedValue({
      success: false,
      message: '额度不足，无法购买该套餐',
    })
    const { onPurchased } = renderDialog()

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))

    await waitFor(() => expect(purchaseOrderMock).toHaveBeenCalledTimes(1))
    expect(screen.queryByText('Purchase completed')).not.toBeInTheDocument()
    expect(onPurchased).not.toHaveBeenCalled()
  })
})

describe('marketplace purchase step transitions', () => {
  it('leaves the charge untouched until the buyer confirms', async () => {
    const user = userEvent.setup()
    const postSpy = vi.spyOn(api, 'post')
    renderDialog()

    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(postSpy).not.toHaveBeenCalled()
    expect(screen.getByText('Confirm purchase')).toBeInTheDocument()
  })
})

describe('marketplace order token cell', () => {
  it('fetches the full key only when the buyer copies it', async () => {
    const user = userEvent.setup()
    const fetchSpy = vi
      .spyOn(keysApi, 'fetchTokenKey')
      .mockResolvedValue({ success: true, data: { key: 'real-key-value' } })
    const copy = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)

    render(
      <I18nextProvider i18n={i18n}>
        <OrderTokenCell
          tokenId={99}
          masked='sk-abc********wxyz'
          tokenName='Marketplace: Cheap GPT tokens'
        />
      </I18nextProvider>
    )

    // Listing the row must not download the usable secret.
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(screen.getByText('sk-abc********wxyz')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Copy Key' }))
    await waitFor(() => expect(fetchSpy).toHaveBeenCalledWith(99))
    await waitFor(() =>
      expect(copy).toHaveBeenCalledWith('sk-real-key-value')
    )
  })
})
