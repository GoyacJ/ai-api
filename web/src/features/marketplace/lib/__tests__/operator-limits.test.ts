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
import { describe, expect, test } from 'vitest'

import { resolveMarketplaceStatusLimits } from '../marketplace-status'

describe('resolveMarketplaceStatusLimits', () => {
  test('reads every bound from a fully populated status payload', () => {
    const limits = resolveMarketplaceStatusLimits({
      marketplace_limits: {
        allowed_channel_types: [1, 14, 43],
        max_listings_per_seller: 10,
        max_package_quota: 500000000000,
        max_package_duration_seconds: 7776000,
        fee_rate: 0.1,
      },
    })

    expect(limits.allowedChannelTypes).toEqual([1, 14, 43])
    expect(limits.maxListingsPerSeller).toBe(10)
    expect(limits.maxPackageQuota).toBe(500000000000)
    expect(limits.maxPackageDurationSeconds).toBe(7776000)
    expect(limits.feeRate).toBe(0.1)
  })

  test('returns no bounds when the field is absent so older backends do not constrain the form', () => {
    const limits = resolveMarketplaceStatusLimits({ marketplace_enabled: true })

    expect(limits.allowedChannelTypes).toBeNull()
    expect(limits.maxPackageQuota).toBeNull()
    expect(limits.maxPackageDurationSeconds).toBeNull()
    expect(limits.feeRate).toBeNull()
  })

  test('returns no bounds for a missing, malformed or non-object payload', () => {
    for (const status of [
      null,
      undefined,
      {},
      { marketplace_limits: 'nope' },
      { marketplace_limits: 42 },
      { marketplace_limits: [1, 2, 3] },
    ]) {
      const limits = resolveMarketplaceStatusLimits(
        status as Record<string, unknown> | null | undefined
      )
      expect(limits.maxPackageQuota).toBeNull()
      expect(limits.allowedChannelTypes).toBeNull()
    }
  })

  test('coerces numeric strings, since option-backed status fields can arrive as strings', () => {
    const limits = resolveMarketplaceStatusLimits({
      marketplace_limits: {
        max_package_quota: '1000',
        max_package_duration_seconds: '600',
        fee_rate: '0.25',
      },
    })

    expect(limits.maxPackageQuota).toBe(1000)
    expect(limits.maxPackageDurationSeconds).toBe(600)
    expect(limits.feeRate).toBe(0.25)
  })

  test('ignores an empty or wholly non-numeric channel type list rather than blocking every type', () => {
    for (const accepted of [[], ['1', 'x'], [null], ['x']]) {
      expect(
        resolveMarketplaceStatusLimits({
          marketplace_limits: { allowed_channel_types: accepted },
        }).allowedChannelTypes
      ).toBeNull()
    }
  })

  test('keeps only the numeric entries of a partially malformed channel type list', () => {
    expect(
      resolveMarketplaceStatusLimits({
        marketplace_limits: { allowed_channel_types: [1, 'x', 43] },
      }).allowedChannelTypes
    ).toEqual([1, 43])
  })

  test('keeps an explicitly zero bound instead of treating it as unset', () => {
    const limits = resolveMarketplaceStatusLimits({
      marketplace_limits: { max_package_quota: 0 },
    })

    expect(limits.maxPackageQuota).toBe(0)
  })
})
