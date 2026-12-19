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

import { formatCompactNumber, formatQuota } from '@/lib/format'

import {
  LISTING_STATUS,
  LISTING_STATUS_CONFIG,
  ORDER_STATUS_CONFIG,
  PACKAGE_MODE,
  PACKAGE_MODE_CONFIG,
  resolvePackageMode,
} from '../constants'
import type { MarketplaceOrder, MarketplacePackage } from '../types'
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

/**
 * Token counts are not money.
 *
 * A token total must never go through `formatQuota`, which rescales the number
 * into the operator's currency and would show a token allowance as a price.
 */
export function formatTokenCount(
  tokens: number | null | undefined,
  locale?: Intl.LocalesArgument
): string {
  return formatCompactNumber(tokens, locale)
}

/** Human readable duration, choosing the largest unit that divides exactly. */
export function formatDurationSeconds(seconds: number, t: TFunction): string {
  if (seconds <= 0) return '-'
  const units = [...DURATION_UNIT_OPTIONS].reverse()
  for (const unit of units) {
    if (seconds % unit.seconds === 0) {
      return `${seconds / unit.seconds} ${t(unit.label)}`
    }
  }
  return `${seconds} ${t('seconds')}`
}

/**
 * The quantity one package sells, in the unit its mode is measured in.
 *
 * Quota packages sell platform quota units, token packages sell normalized
 * tokens and time packages sell seconds of service; callers render the value
 * with the formatter the returned unit names.
 */
export function packageQuantity(pkg: MarketplacePackage): number {
  const { quantityField } = PACKAGE_MODE_CONFIG[resolvePackageMode(pkg.mode)]
  return pkg[quantityField] ?? 0
}

/** Package quantity rendered in its own unit (never mixed across modes). */
export function formatPackageQuantity(
  pkg: MarketplacePackage,
  t: TFunction,
  locale?: Intl.LocalesArgument
): string {
  const unit = PACKAGE_MODE_CONFIG[resolvePackageMode(pkg.mode)].quantityUnit
  if (unit === 'tokens') {
    return `${formatTokenCount(packageQuantity(pkg), locale)} ${t('tokens')}`
  }
  if (unit === 'time') {
    return formatDurationSeconds(packageQuantity(pkg), t)
  }
  return formatQuota(packageQuantity(pkg))
}

/**
 * Remaining/used/total triple for one order, in the order's own unit.
 *
 * For a token order the server keeps
 * `total_tokens = remaining_tokens + reserved_tokens + used_tokens`. The bar
 * reports settled usage as `used` and takes `remaining` straight from the
 * server, so in-flight reservations are already excluded from what is left
 * without being counted twice as consumed.
 */
export interface OrderUsage {
  remain: number
  used: number
  total: number
  unit: 'quota' | 'tokens' | 'time'
}

/**
 * Table/definition label for the quantity a unit measures.
 *
 * Platform quota is never labelled "tokens": the legacy mode sells an amount
 * allowance, so it keeps the quota wording it always had.
 */
export function quantityUnitLabel(unit: OrderUsage['unit']): string {
  if (unit === 'tokens') return 'Tokens'
  if (unit === 'time') return 'Validity'
  return 'Quota'
}

/** The unit a package's sold quantity is measured in. */
export function packageQuantityUnit(
  pkg: MarketplacePackage
): OrderUsage['unit'] {
  return PACKAGE_MODE_CONFIG[resolvePackageMode(pkg.mode)].quantityUnit
}

export function orderUsage(order: MarketplaceOrder): OrderUsage {
  if (resolvePackageMode(order.mode) === PACKAGE_MODE.TOKENS) {
    return {
      remain: order.remaining_tokens,
      used: order.used_tokens,
      total: order.total_tokens,
      unit: 'tokens',
    }
  }
  if (resolvePackageMode(order.mode) === PACKAGE_MODE.TIME) {
    const total = order.duration_seconds
    const served = Math.min(
      Math.max(order.served_seconds, 0),
      Math.max(total, 0)
    )
    return {
      remain: Math.max(total - served, 0),
      used: served,
      total,
      unit: 'time',
    }
  }
  return {
    remain: order.remain_quota,
    used: order.used_quota,
    total: order.total_quota,
    unit: 'quota',
  }
}

/** Render one usage value in the unit the order is measured in. */
export function formatOrderQuantity(
  value: number,
  unit: OrderUsage['unit'],
  t: TFunction,
  locale?: Intl.LocalesArgument
): string {
  if (unit === 'tokens') {
    return `${formatTokenCount(value, locale)} ${t('tokens')}`
  }
  // `formatDurationSeconds` marks "nothing configured" with '-', which would
  // read as "unknown" in a remaining/total pair, so a zero interval is spelled
  // out instead.
  if (unit === 'time') {
    if (value <= 0) return `0 ${t('seconds')}`
    return formatDurationSeconds(value, t)
  }
  return formatQuota(value)
}

export function orderProgressPercent(order: MarketplaceOrder): number {
  const usage = orderUsage(order)
  if (usage.total <= 0) return 0
  const percent = (usage.used / usage.total) * 100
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
