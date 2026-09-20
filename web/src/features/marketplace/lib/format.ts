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
import type { TFunction } from 'i18next'

import {
  LISTING_STATUS,
  LISTING_STATUS_CONFIG,
  ORDER_STATUS_CONFIG,
} from '../constants'
import type { MarketplaceOrder } from '../types'
import { DURATION_UNIT_OPTIONS } from './validation'

export function listingStatusLabel(
  t: TFunction,
  status: string | undefined
): string {
  const config = status ? LISTING_STATUS_CONFIG[status] : undefined
  return config ? t(config.label) : t('Unknown')
}

export function orderStatusLabel(
  t: TFunction,
  status: string | undefined
): string {
  const config = status ? ORDER_STATUS_CONFIG[status] : undefined
  return config ? t(config.label) : t('Unknown')
}

/** Human readable duration, choosing the largest unit that divides exactly. */
export function formatDurationSeconds(
  seconds: number,
  t: TFunction
): string {
  if (seconds <= 0) return '-'
  const units = [...DURATION_UNIT_OPTIONS].reverse()
  for (const unit of units) {
    if (seconds % unit.seconds === 0) {
      return `${seconds / unit.seconds} ${t(unit.label)}`
    }
  }
  return `${seconds} ${t('seconds')}`
}

export function orderProgressPercent(order: MarketplaceOrder): number {
  if (order.total_quota <= 0) return 0
  const used = order.total_quota - order.remain_quota
  const percent = (used / order.total_quota) * 100
  return Math.min(100, Math.max(0, Math.round(percent)))
}

/** Only an active listing can be bought; the seller check happens server-side. */
export function isListingPurchasable(status: string | undefined): boolean {
  return status === LISTING_STATUS.ACTIVE
}

/**
 * Split a `sort_by:sort_order` option value.
 *
 * Only the columns the backend whitelists are accepted; anything else falls
 * back to the default ordering instead of silently sorting by an unknown key.
 */
export function parseListingSort(value: string | undefined): {
  sortBy: string
  sortOrder: string
} {
  const [sortBy, sortOrder] = (value ?? 'created_time:desc').split(':')
  if (sortBy !== 'created_time' && sortBy !== 'updated_time') {
    return { sortBy: 'created_time', sortOrder: 'desc' }
  }
  return { sortBy, sortOrder: sortOrder === 'asc' ? 'asc' : 'desc' }
}
