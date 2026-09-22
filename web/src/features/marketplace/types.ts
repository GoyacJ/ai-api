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
import { z } from 'zod'

// ============================================================================
// Schema helpers
// ============================================================================

/**
 * The Go backend marshals a nil slice or empty string as JSON `null`, while a
 * slice it built with `make(..., 0, n)` arrives as `[]`. Every snapshot list
 * therefore has to tolerate both, and the parsed value must stay a plain array
 * so consumers never re-check for null.
 */
function listOf<T extends z.ZodTypeAny>(schema: T) {
  return z.preprocess(
    (value) => (value == null ? [] : value),
    z.array(schema)
  )
}

function numberOr(fallback: number) {
  return z.preprocess(
    (value) => (value == null ? fallback : value),
    z.coerce.number()
  )
}

function stringOr(fallback: string) {
  return z.preprocess(
    (value) => (value == null ? fallback : value),
    z.string()
  )
}

// ============================================================================
// Snapshot entities (shared by every marketplace view)
// ============================================================================

/** Seller pricing for one model: USD per 1M tokens. */
export const marketplaceModelPriceSchema = z.object({
  model: z.string(),
  input_price: z.coerce.number(),
  output_price: z.coerce.number(),
})

export type MarketplaceModelPrice = z.infer<typeof marketplaceModelPriceSchema>

/** A purchasable package; `quota` and `price` are platform quota units. */
export const marketplacePackageSchema = z.object({
  id: z.string(),
  quota: z.coerce.number(),
  duration_seconds: z.coerce.number(),
  price: z.coerce.number(),
})

export type MarketplacePackage = z.infer<typeof marketplacePackageSchema>

// ============================================================================
// Public listings
// ============================================================================

export const marketplaceListingStatsSchema = z.object({
  completed_orders: numberOr(0),
  refunded_orders: numberOr(0),
  outstanding_orders: numberOr(0),
  refund_rate: numberOr(0),
  probe_success_total: numberOr(0),
  probe_failure_total: numberOr(0),
  probe_consecutive_failures: numberOr(0),
  probe_success_rate: numberOr(0),
  last_probe_time: numberOr(0),
  last_probe_model: stringOr(''),
  last_probe_error: stringOr(''),
})

export type MarketplaceListingStats = z.infer<typeof marketplaceListingStatsSchema>

export const publicListingSchema = z.object({
  id: z.number(),
  title: z.string(),
  description: stringOr(''),
  upstream_mode: stringOr('official'),
  risk_label: stringOr('official_upstream'),
  stats: marketplaceListingStatsSchema,
  models: listOf(marketplaceModelPriceSchema),
  packages: listOf(marketplacePackageSchema),
  status: z.string(),
  created_time: z.number(),
  updated_time: z.number(),
})

export type PublicListing = z.infer<typeof publicListingSchema>

// ============================================================================
// Seller channels
// ============================================================================

export const sellerChannelSchema = z.object({
  id: z.number(),
  type: z.number(),
  name: z.string(),
  /** Comma separated upstream model list. */
  models: stringOr(''),
  group: stringOr(''),
  status: z.number(),
  key_masked: stringOr(''),
  base_url: stringOr(''),
  trust_level: numberOr(0),
  created_time: z.number(),
  listing_id: numberOr(0),
})

export type SellerChannel = z.infer<typeof sellerChannelSchema>

// ============================================================================
// Seller / admin listings
// ============================================================================

export const sellerListingSchema = publicListingSchema.extend({
  seller_id: z.number(),
  channel_id: z.number(),
  fee_rate: numberOr(0),
})

export type SellerListing = z.infer<typeof sellerListingSchema>

// ============================================================================
// Orders
// ============================================================================

export const marketplaceOrderSchema = z.object({
  id: z.number(),
  listing_id: z.number(),
  listing_title: stringOr(''),
  buyer_id: z.number(),
  seller_id: z.number(),
  token_id: z.number(),
  token_name: stringOr(''),
  token_key_masked: stringOr(''),
  total_quota: z.coerce.number(),
  remain_quota: z.coerce.number(),
  used_quota: z.coerce.number(),
  paid_quota: z.coerce.number(),
  status: z.string(),
  created_time: z.number(),
  expired_time: numberOr(0),
  closed_time: numberOr(0),
  model_count: numberOr(0),
  models: listOf(z.string()),
})

export type MarketplaceOrder = z.infer<typeof marketplaceOrderSchema>

// ============================================================================
// Ledger
// ============================================================================

export const ledgerEntrySchema = z.object({
  id: z.number(),
  user_id: z.number(),
  order_id: z.number(),
  type: z.string(),
  amount: z.coerce.number(),
  hold_until: numberOr(0),
  balance_pending: z.coerce.number(),
  balance_available: z.coerce.number(),
  created_time: z.number(),
})

export type LedgerEntry = z.infer<typeof ledgerEntrySchema>

export const ledgerSummarySchema = z.object({
  pending: z.coerce.number(),
  available: z.coerce.number(),
  held: z.coerce.number(),
  withdrawable: z.coerce.number(),
})

export type LedgerSummary = z.infer<typeof ledgerSummarySchema>

// ============================================================================
// Admin settings
// ============================================================================

export const marketplaceSettingsSchema = z.object({
  enabled: z.boolean(),
  fee_rate: z.coerce.number(),
  allowed_channel_types: listOf(z.coerce.number()),
  pause_refund_after_seconds: z.coerce.number(),
  max_listings_per_seller: z.coerce.number(),
  max_package_duration_seconds: z.coerce.number(),
  max_package_quota: z.coerce.number(),
  custom_enabled: z.boolean(),
  custom_hold_seconds: z.coerce.number(),
  custom_require_review: z.boolean(),
  custom_seller_min_account_age_seconds: z.coerce.number(),
  custom_probe_interval_seconds: z.coerce.number(),
  custom_channel_usage_deviation_threshold: z.coerce.number().default(0.5),
})

export type MarketplaceSettings = z.infer<typeof marketplaceSettingsSchema>

// ============================================================================
// Requests
// ============================================================================

/** Uploaded seller channel; phase one accepts no `base_url`. */
export interface SellerChannelCreateRequest {
  type: number
  key: string
  models: string
  name: string
  base_url?: string
  upstream_mode?: 'official' | 'custom'
}

export interface SellerChannelUpdateRequest {
  key?: string
  models?: string
  name?: string
  base_url?: string
  upstream_mode?: 'official' | 'custom'
}

export interface ListingInputRequest {
  title: string
  description: string
  channel_id: number
  models: MarketplaceModelPrice[]
  packages: MarketplacePackage[]
}

export interface PurchaseOrderRequest {
  listing_id: number
  package_id: string
  consent?: boolean
  consent_time?: number
}

export interface ChannelTestResult {
  success_all: boolean
  results: Record<string, string>
}

export interface RefundResult {
  order_id: number
  refund_quota: number
  seller_debt: number
}

export interface BanListingResult {
  id: number
  status: string
  refunded: number
}

export const marketplaceDisputeSchema = z.object({
  id: z.number(),
  order_id: z.number(),
  listing_id: z.number(),
  buyer_id: z.number(),
  seller_id: z.number(),
  reason: z.string(),
  status: z.string(),
  refund_rate: numberOr(0),
  resolution: stringOr(''),
  refund_quota: numberOr(0),
  resolver_id: numberOr(0),
  created_time: numberOr(0),
  resolved_time: numberOr(0),
})

export type MarketplaceDispute = z.infer<typeof marketplaceDisputeSchema>

// ============================================================================
// Shared response types
// ============================================================================

export interface MarketplaceApiResponse<T = unknown> {
  success: boolean
  message?: string
  data?: T
}

export interface MarketplacePage<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}
