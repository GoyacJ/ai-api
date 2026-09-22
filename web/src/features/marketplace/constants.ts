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
import type { StatusVariant } from '@/components/status-badge'

// ============================================================================
// Listing status
// ============================================================================

export const LISTING_STATUS = {
  DRAFT: 'draft',
  PENDING_REVIEW: 'pending_review',
  ACTIVE: 'active',
  PAUSED: 'paused',
  BANNED: 'banned',
  DISPUTED: 'disputed',
} as const

export type ListingStatus = (typeof LISTING_STATUS)[keyof typeof LISTING_STATUS]

/** `label` is an i18n key; render it with `t(config.label)`. */
export const LISTING_STATUS_CONFIG: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  [LISTING_STATUS.DRAFT]: { label: 'Draft', variant: 'neutral' },
  [LISTING_STATUS.PENDING_REVIEW]: {
    label: 'Pending Review',
    variant: 'warning',
  },
  [LISTING_STATUS.ACTIVE]: { label: 'Active', variant: 'success' },
  [LISTING_STATUS.PAUSED]: { label: 'Paused', variant: 'warning' },
  [LISTING_STATUS.BANNED]: { label: 'Banned', variant: 'danger' },
  [LISTING_STATUS.DISPUTED]: { label: 'Disputed', variant: 'danger' },
}

export const LISTING_STATUS_OPTIONS = [
  { value: LISTING_STATUS.DRAFT, label: 'Draft' },
  { value: LISTING_STATUS.PENDING_REVIEW, label: 'Pending Review' },
  { value: LISTING_STATUS.ACTIVE, label: 'Active' },
  { value: LISTING_STATUS.PAUSED, label: 'Paused' },
  { value: LISTING_STATUS.BANNED, label: 'Banned' },
] as const

// ============================================================================
// Order status
// ============================================================================

export const ORDER_STATUS = {
  ACTIVE: 'active',
  EXHAUSTED: 'exhausted',
  EXPIRED: 'expired',
  REFUNDED: 'refunded',
  CANCELLED: 'cancelled',
} as const

export const ORDER_STATUS_CONFIG: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  [ORDER_STATUS.ACTIVE]: { label: 'Active', variant: 'success' },
  [ORDER_STATUS.EXHAUSTED]: { label: 'Exhausted', variant: 'neutral' },
  [ORDER_STATUS.EXPIRED]: { label: 'Expired', variant: 'warning' },
  [ORDER_STATUS.REFUNDED]: { label: 'Refunded', variant: 'info' },
  [ORDER_STATUS.CANCELLED]: { label: 'Cancelled', variant: 'neutral' },
}

export const ORDER_STATUS_OPTIONS = [
  { value: ORDER_STATUS.ACTIVE, label: 'Active' },
  { value: ORDER_STATUS.EXHAUSTED, label: 'Exhausted' },
  { value: ORDER_STATUS.EXPIRED, label: 'Expired' },
  { value: ORDER_STATUS.REFUNDED, label: 'Refunded' },
  { value: ORDER_STATUS.CANCELLED, label: 'Cancelled' },
] as const

/** Only a paused or banned listing lets the buyer ask for a refund. */
export function isBuyerRefundable(
  orderStatus: string,
  listingStatus: string | undefined
): boolean {
  if (orderStatus !== ORDER_STATUS.ACTIVE) return false
  return (
    listingStatus === LISTING_STATUS.PAUSED ||
    listingStatus === LISTING_STATUS.BANNED
  )
}

// ============================================================================
// Ledger
// ============================================================================

export const LEDGER_TYPE_CONFIG: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  pending: { label: 'Pending', variant: 'warning' },
  release: { label: 'Released', variant: 'success' },
  refund: { label: 'Refunded', variant: 'info' },
  fee: { label: 'Platform fee', variant: 'neutral' },
  withdraw: { label: 'Withdrawal', variant: 'info' },
}

// ============================================================================
// Public listing sorting
// ============================================================================

export const LISTING_SORT_OPTIONS = [
  { value: 'created_time:desc', label: 'Newest first' },
  { value: 'created_time:asc', label: 'Oldest first' },
  { value: 'updated_time:desc', label: 'Recently updated' },
] as const

export const DEFAULT_LISTING_SORT = 'created_time:desc'

// ============================================================================
// Channel status (mirrors the channel management module)
// ============================================================================

export const SELLER_CHANNEL_STATUS = {
  UNKNOWN: 0,
  ENABLED: 1,
  MANUAL_DISABLED: 2,
  AUTO_DISABLED: 3,
} as const

export const SELLER_CHANNEL_STATUS_CONFIG: Record<
  number,
  { label: string; variant: StatusVariant }
> = {
  [SELLER_CHANNEL_STATUS.UNKNOWN]: { label: 'Unknown', variant: 'neutral' },
  [SELLER_CHANNEL_STATUS.ENABLED]: { label: 'Enabled', variant: 'success' },
  [SELLER_CHANNEL_STATUS.MANUAL_DISABLED]: {
    label: 'Disabled',
    variant: 'neutral',
  },
  [SELLER_CHANNEL_STATUS.AUTO_DISABLED]: {
    label: 'Auto Disabled',
    variant: 'danger',
  },
}

// ============================================================================
// Channel type whitelist
// ============================================================================

export interface MarketplaceChannelTypeOption {
  value: number
  label: string
}

/**
 * Phase-one channel types the marketplace accepts by default.
 *
 * Capability gap: the operator whitelist lives only in the admin-only
 * `GET /api/marketplace/admin/settings` response (`marketplace_setting`), and
 * there is no public endpoint a seller may read. This list mirrors the shipped
 * default so sellers see a usable selector; when it drifts from the operator
 * configuration the server rejects the upload and its message names the type.
 * Administrators — who can read the settings endpoint — always see the
 * authoritative list instead.
 */
export const DEFAULT_MARKETPLACE_CHANNEL_TYPES = [1, 14, 16, 17, 24, 25, 43]

// ============================================================================
// Messages (values are i18n keys; always render through `t(...)`)
// ============================================================================

export const SUCCESS_MESSAGES = {
  CHANNEL_CREATED: 'Channel created',
  CHANNEL_UPDATED: 'Channel updated',
  CHANNEL_DELETED: 'Channel deleted',
  LISTING_CREATED: 'Listing created',
  LISTING_UPDATED: 'Listing updated',
  LISTING_DELETED: 'Listing deleted',
  LISTING_PUBLISHED: 'Listing published',
  LISTING_PAUSED: 'Listing paused',
  LISTING_BANNED: 'Listing banned',
  ORDER_CREATED: 'Purchase completed',
  ORDER_REFUNDED: 'Refund completed',
  WITHDRAW_SUCCEEDED: 'Withdrawal submitted',
  SETTINGS_SAVED: 'Settings saved',
} as const

export const ERROR_MESSAGES = {
  UNEXPECTED: 'Something went wrong!',
  LOAD_FAILED: 'Failed to load data',
  CHANNEL_SAVE_FAILED: 'Failed to save channel',
  CHANNEL_DELETE_FAILED: 'Failed to delete channel',
  LISTING_SAVE_FAILED: 'Failed to save listing',
  LISTING_DELETE_FAILED: 'Failed to delete listing',
  LISTING_PUBLISH_FAILED: 'Failed to publish listing',
  LISTING_PAUSE_FAILED: 'Failed to pause listing',
  LISTING_BAN_FAILED: 'Failed to ban listing',
  PURCHASE_FAILED: 'Purchase failed',
  REFUND_FAILED: 'Refund failed',
  WITHDRAW_FAILED: 'Withdrawal failed',
  SETTINGS_SAVE_FAILED: 'Failed to save settings',
} as const
