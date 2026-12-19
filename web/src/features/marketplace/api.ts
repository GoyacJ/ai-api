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
import { api } from '@/lib/api'

import {
  ledgerEntrySchema,
  ledgerSummarySchema,
  marketplaceEndpointEligibilitySchema,
  marketplaceOrderSchema,
  marketplaceSettingsSchema,
  publicListingSchema,
  sellerChannelSchema,
  sellerListingSchema,
  marketplaceDisputeSchema,
  type BanListingResult,
  type ChannelTestResult,
  type LedgerEntry,
  type LedgerSummary,
  type ListingInputRequest,
  type MarketplaceApiResponse,
  type MarketplaceOrder,
  type MarketplacePage,
  type MarketplaceDispute,
  type MarketplaceEndpointEligibility,
  type MarketplaceSettings,
  type PublicListing,
  type PurchaseOrderRequest,
  type RefundResult,
  type SellerChannel,
  type SellerChannelCreateRequest,
  type SellerChannelUpdateRequest,
  type SellerListing,
} from './types'

/** Every marketplace route returns 404 while the operator switch is off. */
export const MARKETPLACE_DISABLED_STATUS = 404

export function isMarketplaceDisabledError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false
  const response = (error as { response?: { status?: number } }).response
  return response?.status === MARKETPLACE_DISABLED_STATUS
}

function readString(value: unknown): string | undefined {
  if (value === undefined || value === null || value === '') return undefined
  return String(value)
}

function toQuery(params: object): string {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    const resolved = readString(value)
    if (resolved !== undefined) search.set(key, resolved)
  }
  const query = search.toString()
  return query === '' ? '' : `?${query}`
}

/**
 * Normalize one page of a marketplace list.
 *
 * The backend marshals empty Go slices as `null` and returns quota fields as
 * numbers, so every item is parsed through its schema before it reaches a
 * component or a table column.
 */
function parsePage<T>(
  data: MarketplacePage<unknown> | undefined,
  parseItem: (value: unknown) => T
): MarketplacePage<T> {
  return {
    items: (data?.items ?? []).map(parseItem),
    total: data?.total ?? 0,
    page: data?.page ?? 1,
    page_size: data?.page_size ?? 0,
  }
}

function parseSettings(
  data: MarketplaceSettings | undefined
): MarketplaceSettings | undefined {
  if (!data) return undefined
  return marketplaceSettingsSchema.parse(data)
}

// ============================================================================
// Public listings
// ============================================================================

export interface PublicListingQuery {
  p?: number
  size?: number
  model?: string
  keyword?: string
  sort_by?: string
  sort_order?: string
}

export async function getPublicListings(
  params: PublicListingQuery = {}
): Promise<MarketplaceApiResponse<MarketplacePage<PublicListing>>> {
  const res = await api.get(`/api/marketplace/listings${toQuery(params)}`)
  const body = res.data as MarketplaceApiResponse<MarketplacePage<unknown>>
  return {
    ...body,
    data: body.data
      ? parsePage(body.data, (item) => publicListingSchema.parse(item))
      : undefined,
  }
}

export async function getPublicListing(
  id: number
): Promise<MarketplaceApiResponse<PublicListing>> {
  const res = await api.get(`/api/marketplace/listings/${id}`)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? publicListingSchema.parse(body.data) : undefined,
  }
}

// ============================================================================
// Seller channels
// ============================================================================

export async function getSellerChannels(): Promise<
  MarketplaceApiResponse<SellerChannel[]>
> {
  const res = await api.get('/api/user/marketplace/channels')
  const body = res.data as MarketplaceApiResponse<unknown[]>
  return {
    ...body,
    data: (body.data ?? []).map((item) => sellerChannelSchema.parse(item)),
  }
}

/**
 * Fetch the server-published sellable endpoint list. The rules live on the
 * server, so the UI mirrors them rather than restating them.
 */
/**
 * Read the server-published endpoint eligibility list.
 *
 * The wire shape is a wrapper object (`{ endpoints: [...] }`), not the array
 * itself; the function unwraps it so callers receive the list directly.
 */
export async function getSellableEndpoints(): Promise<
  MarketplaceApiResponse<MarketplaceEndpointEligibility[]>
> {
  const res = await api.get('/api/user/marketplace/endpoints')
  const body = res.data as MarketplaceApiResponse<{ endpoints?: unknown[] }>
  return {
    ...body,
    data: (body.data?.endpoints ?? []).map((item) =>
      marketplaceEndpointEligibilitySchema.parse(item)
    ),
  }
}

export async function createSellerChannel(
  data: SellerChannelCreateRequest
): Promise<MarketplaceApiResponse<SellerChannel>> {
  const res = await api.post('/api/user/marketplace/channels', data)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? sellerChannelSchema.parse(body.data) : undefined,
  }
}

export async function updateSellerChannel(
  id: number,
  data: SellerChannelUpdateRequest
): Promise<MarketplaceApiResponse<SellerChannel>> {
  const res = await api.put(`/api/user/marketplace/channels/${id}`, data)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? sellerChannelSchema.parse(body.data) : undefined,
  }
}

export async function deleteSellerChannel(
  id: number
): Promise<MarketplaceApiResponse<{ id: number }>> {
  const res = await api.delete(`/api/user/marketplace/channels/${id}`)
  return res.data
}

export async function testSellerChannel(
  id: number,
  model?: string
): Promise<MarketplaceApiResponse<ChannelTestResult>> {
  const res = await api.post(
    `/api/user/marketplace/channels/${id}/test`,
    undefined,
    model ? { params: { model } } : undefined
  )
  return res.data
}

/**
 * Discover the model list of a saved seller channel from its upstream.
 *
 * The server resolves the stored connection settings itself, so no credential
 * ever leaves the browser, and the response is a plain list of upstream model
 * names.
 */
export async function fetchSellerChannelModels(
  id: number
): Promise<MarketplaceApiResponse<string[]>> {
  const res = await api.post(
    `/api/user/marketplace/channels/${id}/fetch_models`
  )
  return res.data
}

export async function fetchSellerChannelDraftModels(data: {
  type: number
  key: string
  upstream_mode: string
  base_url?: string
}): Promise<MarketplaceApiResponse<string[]>> {
  const res = await api.post(
    '/api/user/marketplace/channels/fetch_models',
    data
  )
  return res.data
}

// ============================================================================
// Seller listings
// ============================================================================

export async function getSellerListings(): Promise<
  MarketplaceApiResponse<SellerListing[]>
> {
  const res = await api.get('/api/user/marketplace/listings')
  const body = res.data as MarketplaceApiResponse<unknown[]>
  return {
    ...body,
    data: (body.data ?? []).map((item) => sellerListingSchema.parse(item)),
  }
}

export async function createSellerListing(
  data: ListingInputRequest
): Promise<MarketplaceApiResponse<SellerListing>> {
  const res = await api.post('/api/user/marketplace/listings', data)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? sellerListingSchema.parse(body.data) : undefined,
  }
}

export async function updateSellerListing(
  id: number,
  data: ListingInputRequest
): Promise<MarketplaceApiResponse<SellerListing>> {
  const res = await api.put(`/api/user/marketplace/listings/${id}`, data)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? sellerListingSchema.parse(body.data) : undefined,
  }
}

export async function publishSellerListing(
  id: number
): Promise<MarketplaceApiResponse<SellerListing>> {
  const res = await api.post(`/api/user/marketplace/listings/${id}/publish`)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? sellerListingSchema.parse(body.data) : undefined,
  }
}

export async function pauseSellerListing(
  id: number
): Promise<MarketplaceApiResponse<{ id: number; status: string }>> {
  const res = await api.post(`/api/user/marketplace/listings/${id}/pause`)
  return res.data
}

export async function deleteSellerListing(
  id: number
): Promise<MarketplaceApiResponse<{ id: number }>> {
  const res = await api.delete(`/api/user/marketplace/listings/${id}`)
  return res.data
}

// ============================================================================
// Buyer orders
// ============================================================================

export interface OrderQuery {
  p?: number
  size?: number
  listing_id?: number
  buyer_id?: number
  seller_id?: number
  status?: string
}

export async function getBuyerOrders(
  params: OrderQuery = {}
): Promise<MarketplaceApiResponse<MarketplacePage<MarketplaceOrder>>> {
  const res = await api.get(`/api/user/marketplace/orders${toQuery(params)}`)
  const body = res.data as MarketplaceApiResponse<MarketplacePage<unknown>>
  return {
    ...body,
    data: body.data
      ? parsePage(body.data, (item) => marketplaceOrderSchema.parse(item))
      : undefined,
  }
}

export async function purchaseOrder(
  data: PurchaseOrderRequest
): Promise<MarketplaceApiResponse<MarketplaceOrder>> {
  const res = await api.post('/api/user/marketplace/orders', data)
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? marketplaceOrderSchema.parse(body.data) : undefined,
  }
}

export async function refundBuyerOrder(
  id: number
): Promise<MarketplaceApiResponse<RefundResult>> {
  const res = await api.post(`/api/user/marketplace/orders/${id}/refund`)
  return res.data
}

export async function disputeBuyerOrder(
  id: number,
  reason: string
): Promise<MarketplaceApiResponse<MarketplaceDispute>> {
  const res = await api.post(`/api/user/marketplace/orders/${id}/dispute`, {
    reason,
  })
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? marketplaceDisputeSchema.parse(body.data) : undefined,
  }
}

// ============================================================================
// Seller ledger and withdrawal
// ============================================================================

export async function getSellerLedger(
  params: { p?: number; size?: number } = {}
): Promise<MarketplaceApiResponse<MarketplacePage<LedgerEntry>>> {
  const res = await api.get(`/api/user/marketplace/ledger${toQuery(params)}`)
  const body = res.data as MarketplaceApiResponse<MarketplacePage<unknown>>
  return {
    ...body,
    data: body.data
      ? parsePage(body.data, (item) => ledgerEntrySchema.parse(item))
      : undefined,
  }
}

export async function getSellerLedgerSummary(): Promise<
  MarketplaceApiResponse<LedgerSummary>
> {
  const res = await api.get('/api/user/marketplace/ledger/summary')
  const body = res.data as MarketplaceApiResponse<unknown>
  return {
    ...body,
    data: body.data ? ledgerSummarySchema.parse(body.data) : undefined,
  }
}

export async function withdrawSellerBalance(
  amount: number
): Promise<MarketplaceApiResponse<{ available: number; pending: number }>> {
  const res = await api.post('/api/user/marketplace/withdraw', { amount })
  return res.data
}

// ============================================================================
// Admin
// ============================================================================

export interface AdminListingQuery {
  p?: number
  size?: number
  status?: string
  seller_id?: number
  model?: string
  keyword?: string
}

export async function getAdminListings(
  params: AdminListingQuery = {}
): Promise<MarketplaceApiResponse<MarketplacePage<SellerListing>>> {
  const res = await api.get(`/api/marketplace/admin/listings${toQuery(params)}`)
  const body = res.data as MarketplaceApiResponse<MarketplacePage<unknown>>
  return {
    ...body,
    data: body.data
      ? parsePage(body.data, (item) => sellerListingSchema.parse(item))
      : undefined,
  }
}

export async function banAdminListing(
  id: number
): Promise<MarketplaceApiResponse<BanListingResult>> {
  const res = await api.post(`/api/marketplace/admin/listings/${id}/ban`)
  return res.data
}

export async function approveAdminListing(
  id: number
): Promise<MarketplaceApiResponse<{ id: number; status: string }>> {
  const res = await api.post(`/api/marketplace/admin/listings/${id}/approve`)
  return res.data
}

export interface AdminDisputeQuery {
  p?: number
  size?: number
  status?: string
  order_id?: number
  seller_id?: number
  buyer_id?: number
}

export async function getAdminDisputes(
  params: AdminDisputeQuery = {}
): Promise<MarketplaceApiResponse<MarketplacePage<MarketplaceDispute>>> {
  const res = await api.get(`/api/marketplace/admin/disputes${toQuery(params)}`)
  const body = res.data as MarketplaceApiResponse<MarketplacePage<unknown>>
  return {
    ...body,
    data: body.data
      ? parsePage(body.data, (item) => marketplaceDisputeSchema.parse(item))
      : undefined,
  }
}

export async function resolveAdminDispute(
  id: number,
  data: { refund_rate: number; reject: boolean; resolution: string }
): Promise<
  MarketplaceApiResponse<{
    dispute: MarketplaceDispute
    refund_quota: number
    seller_debt: number
  }>
> {
  const res = await api.post(
    `/api/marketplace/admin/disputes/${id}/resolve`,
    data
  )
  return res.data
}

export async function getAdminOrders(
  params: OrderQuery = {}
): Promise<MarketplaceApiResponse<MarketplacePage<MarketplaceOrder>>> {
  const res = await api.get(`/api/marketplace/admin/orders${toQuery(params)}`)
  const body = res.data as MarketplaceApiResponse<MarketplacePage<unknown>>
  return {
    ...body,
    data: body.data
      ? parsePage(body.data, (item) => marketplaceOrderSchema.parse(item))
      : undefined,
  }
}

export async function refundAdminOrder(
  id: number
): Promise<MarketplaceApiResponse<RefundResult>> {
  const res = await api.post(`/api/marketplace/admin/orders/${id}/refund`)
  return res.data
}

export async function getAdminSettings(): Promise<
  MarketplaceApiResponse<MarketplaceSettings>
> {
  const res = await api.get('/api/marketplace/admin/settings')
  const body = res.data as MarketplaceApiResponse<MarketplaceSettings>
  return { ...body, data: parseSettings(body.data) }
}
