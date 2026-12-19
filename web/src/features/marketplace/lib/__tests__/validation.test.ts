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
import { describe, expect, test } from 'vitest'

import { marketplacePackageSchema, publicListingSchema } from '../../types'
import {
  durationUnitSeconds,
  emptyPackageFormValues,
  formValuesToListingInput,
  getChannelFormSchema,
  getListingFormSchema,
  listingToFormValues,
  UNBOUNDED_LISTING_LIMITS,
  type ListingFormValues,
  type ListingLimits,
} from '../validation'

const t = ((key: string) => key) as TFunction

const UNBOUNDED: ListingLimits = UNBOUNDED_LISTING_LIMITS

/** A legacy quota package; the mode is explicit on every new submission. */
function quotaPackage(
  overrides: Partial<ListingFormValues['packages'][number]> = {}
) {
  return {
    id: 'starter',
    mode: 'quota' as const,
    quota: 10,
    total_tokens: 0,
    duration_value: 30,
    duration_unit: 'days' as const,
    max_requests_per_minute: 0,
    max_concurrency: 0,
    price: 5,
    ...overrides,
  }
}

function validListing(
  overrides: Partial<ListingFormValues> = {}
): ListingFormValues {
  return {
    channel_id: 3,
    title: 'Cheap tokens',
    description: 'Fast relay',
    models: [{ model: 'gpt-4o', input_price: 2.5, output_price: 10 }],
    packages: [quotaPackage()],
    endpoints: [],
    ...overrides,
  }
}

describe('marketplace listing form validation', () => {
  test('accepts a listing whose prices and package stay inside the platform bounds', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    expect(schema.safeParse(validListing()).success).toBe(true)
  })

  test('rejects a negative model price because the server refuses it too', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({
        models: [{ model: 'gpt-4o', input_price: -1, output_price: 10 }],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Input price cannot be negative'
    )
  })

  test('rejects a package quota above the configured platform limit', () => {
    const schema = getListingFormSchema(t, {
      ...UNBOUNDED,
      maxQuota: 1_000,
    })
    const result = schema.safeParse(
      validListing({
        packages: [quotaPackage({ quota: 1_001 })],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Package quota exceeds the platform limit'
    )
  })

  test('rejects a package validity above the configured platform limit regardless of unit', () => {
    const schema = getListingFormSchema(t, {
      ...UNBOUNDED,
      maxDurationSeconds: 86_400,
    })
    // Two days in hours exceeds the one-day bound once converted.
    const result = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({ duration_value: 48, duration_unit: 'hours' }),
        ],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Package validity exceeds the platform limit'
    )
  })

  test('rejects duplicate models and duplicate package ids', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const duplicateModels = schema.safeParse(
      validListing({
        models: [
          { model: 'gpt-4o', input_price: 1, output_price: 2 },
          { model: 'gpt-4o', input_price: 3, output_price: 4 },
        ],
      })
    )
    expect(duplicateModels.success).toBe(false)
    expect(JSON.stringify(duplicateModels.error?.issues)).toContain(
      'Duplicate model'
    )

    const duplicatePackages = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({ duration_value: 1, duration_unit: 'days' }),
          quotaPackage({
            quota: 20,
            duration_value: 1,
            duration_unit: 'days',
            price: 9,
          }),
        ],
      })
    )
    expect(duplicatePackages.success).toBe(false)
    expect(JSON.stringify(duplicatePackages.error?.issues)).toContain(
      'Duplicate package ID'
    )
  })

  test('requires a title and at least one model and package', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({ title: '   ', models: [], packages: [] })
    )
    expect(result.success).toBe(false)
    const issues = JSON.stringify(result.error?.issues)
    expect(issues).toContain('Please enter a listing title')
    expect(issues).toContain('Please add at least one model price')
    expect(issues).toContain('Please add at least one package')
  })

  test('converts the display amounts back into quota units, keeping USD prices verbatim', () => {
    const payload = formValuesToListingInput(
      validListing({
        models: [{ model: 'gpt-4o', input_price: 2.5, output_price: 10 }],
        packages: [
          quotaPackage({
            quota: 1,
            duration_value: 2,
            duration_unit: 'hours',
            price: 0.5,
          }),
        ],
      })
    )
    // Model prices are USD per 1M tokens and must not be rescaled.
    expect(payload.models).toEqual([
      { model: 'gpt-4o', input_price: 2.5, output_price: 10 },
    ])
    expect(payload.packages[0].duration_seconds).toBe(2 * 3600)
    expect(payload.packages[0].quota).toBeGreaterThan(0)
    expect(payload.packages[0].price).toBeGreaterThan(0)
  })
})

describe('marketplace package mode validation', () => {
  test('accepts a token package that only sets a token total', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({
            mode: 'tokens',
            quota: 0,
            total_tokens: 2_000_000,
            duration_value: 0,
            duration_unit: 'seconds',
          }),
        ],
      })
    )
    expect(result.success).toBe(true)
  })

  test('accepts a time package with a validity and no per-order limits', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({
            mode: 'time',
            quota: 0,
            duration_value: 7,
            duration_unit: 'days',
          }),
        ],
      })
    )
    expect(result.success).toBe(true)
  })

  test('rejects a quota package that also carries a token total', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({
        packages: [quotaPackage({ total_tokens: 1_000_000 })],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Only a token package can set a token total'
    )
  })

  test('rejects a legacy quota package that also carries request limits', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({
        packages: [quotaPackage({ max_requests_per_minute: 60 })],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Only a time package can set request limits'
    )
  })

  test('rejects a token package with a validity because the mode never expires', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({
            mode: 'tokens',
            quota: 0,
            total_tokens: 1000,
            duration_value: 30,
            duration_unit: 'days',
          }),
        ],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'A token package does not expire and cannot set a validity'
    )
  })

  test('rejects a token package whose total is not a positive whole number', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    for (const total of [0, -5, 1.5]) {
      const result = schema.safeParse(
        validListing({
          packages: [
            quotaPackage({
              mode: 'tokens',
              quota: 0,
              total_tokens: total,
              duration_value: 0,
              duration_unit: 'seconds',
            }),
          ],
        })
      )
      expect(result.success).toBe(false)
      expect(JSON.stringify(result.error?.issues)).toContain(
        'Package token total must be greater than 0'
      )
    }
  })

  test('rejects a legacy package without a quota', () => {
    const schema = getListingFormSchema(t, UNBOUNDED)
    const result = schema.safeParse(
      validListing({ packages: [quotaPackage({ quota: 0 })] })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Package quota must be greater than 0'
    )
  })

  test('enforces the operator token, rate and concurrency bounds', () => {
    const schema = getListingFormSchema(t, {
      ...UNBOUNDED,
      maxTokens: 1_000_000,
      maxRequestsPerMinute: 600,
      maxConcurrency: 10,
    })
    const tokenResult = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({
            mode: 'tokens',
            quota: 0,
            total_tokens: 1_000_001,
            duration_value: 0,
            duration_unit: 'seconds',
          }),
        ],
      })
    )
    expect(JSON.stringify(tokenResult.error?.issues)).toContain(
      'Package token total exceeds the platform limit'
    )

    const timeResult = schema.safeParse(
      validListing({
        packages: [
          quotaPackage({
            mode: 'time',
            quota: 0,
            max_requests_per_minute: 601,
            max_concurrency: 11,
          }),
        ],
      })
    )
    const issues = JSON.stringify(timeResult.error?.issues)
    expect(issues).toContain('Requests per minute exceeds the platform limit')
    expect(issues).toContain('Max concurrency exceeds the platform limit')
  })
})

describe('marketplace listing form submission by mode', () => {
  test('submits a token package with the token total verbatim and no expiry', () => {
    const payload = formValuesToListingInput(
      validListing({
        packages: [
          quotaPackage({
            mode: 'tokens',
            quota: 0,
            total_tokens: 2_500_000,
            duration_value: 0,
            duration_unit: 'seconds',
            price: 1,
          }),
        ],
      })
    )
    // A token total is a count: it must not be rescaled like a money amount.
    expect(payload.packages[0].total_tokens).toBe(2_500_000)
    expect(payload.packages[0].mode).toBe('tokens')
    expect(payload.packages[0].price).toBeGreaterThan(0)
    // The other modes' quantities are omitted, not sent as zero, because the
    // server rejects a package that sets two modes at once.
    expect(payload.packages[0]).not.toHaveProperty('quota')
    expect(payload.packages[0]).not.toHaveProperty('duration_seconds')
    expect(payload.packages[0]).not.toHaveProperty('max_requests_per_minute')
    expect(payload.packages[0]).not.toHaveProperty('max_concurrency')
  })

  test('submits a time package with its seconds, rate and concurrency', () => {
    const payload = formValuesToListingInput(
      validListing({
        packages: [
          quotaPackage({
            mode: 'time',
            quota: 0,
            duration_value: 3,
            duration_unit: 'hours',
            max_requests_per_minute: 120,
            max_concurrency: 4,
          }),
        ],
      })
    )
    expect(payload.packages[0].mode).toBe('time')
    expect(payload.packages[0].duration_seconds).toBe(3 * 3600)
    expect(payload.packages[0].max_requests_per_minute).toBe(120)
    expect(payload.packages[0].max_concurrency).toBe(4)
    expect(payload.packages[0]).not.toHaveProperty('total_tokens')
    expect(payload.packages[0]).not.toHaveProperty('quota')
  })

  test('submits a legacy quota package as quota units with no token or limit fields', () => {
    const payload = formValuesToListingInput(validListing())
    expect(payload.packages[0].mode).toBe('quota')
    expect(payload.packages[0].quota).toBeGreaterThan(0)
    expect(payload.packages[0].duration_seconds).toBe(30 * 86400)
    expect(payload.packages[0]).not.toHaveProperty('total_tokens')
    expect(payload.packages[0]).not.toHaveProperty('max_requests_per_minute')
    expect(payload.packages[0]).not.toHaveProperty('max_concurrency')
  })
})

describe('marketplace listing form loading', () => {
  test('loads a legacy package without a mode as a legacy quota package', () => {
    // A listing written before modes existed carries no `mode` at all; the
    // schema has to keep accepting it and report the legacy mode.
    const legacy = marketplacePackageSchema.parse({
      id: 'legacy',
      quota: 500_000,
      duration_seconds: 86_400,
      price: 100_000,
    })
    expect(legacy.mode).toBe('quota')

    const values = listingToFormValues({
      channel_id: 3,
      title: 'Legacy listing',
      description: '',
      models: [{ model: 'gpt-4o', input_price: 1, output_price: 2 }],
      packages: [legacy],
    })
    expect(values.packages[0].mode).toBe('quota')
    expect(values.packages[0].quota).toBeGreaterThan(0)
    expect(values.packages[0].duration_value).toBe(86_400)
    expect(values.packages[0].total_tokens).toBe(0)
  })

  test('rejects a package mode the server never defined instead of trusting it', () => {
    const parsed = marketplacePackageSchema.parse({
      id: 'weird',
      mode: 'subscription',
      quota: 10,
      duration_seconds: 60,
      price: 5,
    })
    expect(parsed.mode).toBe('quota')
  })

  test('keeps token totals and durations out of the currency conversion', () => {
    const values = listingToFormValues({
      channel_id: 3,
      title: 'Mixed modes',
      description: '',
      models: [{ model: 'gpt-4o', input_price: 1, output_price: 2 }],
      packages: [
        {
          id: 'tokens',
          mode: 'tokens',
          quota: 0,
          total_tokens: 2_000_000,
          duration_seconds: 0,
          price: 50_000,
          max_requests_per_minute: 0,
          max_concurrency: 0,
        },
        {
          id: 'time',
          mode: 'time',
          quota: 0,
          total_tokens: 0,
          duration_seconds: 3_600,
          price: 25_000,
          max_requests_per_minute: 60,
          max_concurrency: 2,
        },
      ],
    })
    expect(values.packages[0].total_tokens).toBe(2_000_000)
    expect(values.packages[0].duration_value).toBe(0)
    expect(values.packages[1].duration_value).toBe(3_600)
    expect(values.packages[1].max_requests_per_minute).toBe(60)
    expect(values.packages[1].max_concurrency).toBe(2)
    // Only the price is money and goes through the display-amount conversion.
    expect(values.packages[0].price).toBeGreaterThan(0)
  })

  test('seeds a new package with only its own mode fields', () => {
    const tokenPackage = emptyPackageFormValues('tokens', 2)
    expect(tokenPackage.id).toBe('package-2')
    expect(tokenPackage.quota).toBe(0)
    expect(tokenPackage.duration_value).toBe(0)
    expect(tokenPackage.max_requests_per_minute).toBe(0)
    expect(tokenPackage.max_concurrency).toBe(0)
    expect(tokenPackage.total_tokens).toBeGreaterThan(0)

    const timePackage = emptyPackageFormValues('time', 3)
    expect(timePackage.total_tokens).toBe(0)
    expect(timePackage.quota).toBe(0)
    expect(timePackage.duration_value).toBeGreaterThan(0)
    expect(timePackage.max_requests_per_minute).toBe(0)
    expect(timePackage.max_concurrency).toBe(0)
  })
})

describe('marketplace channel form validation', () => {
  const allowed = [1, 14]

  test('requires a key when the channel is created', () => {
    const schema = getChannelFormSchema(t, allowed, true)
    const result = schema.safeParse({
      type: 1,
      name: 'OpenAI resale',
      key: '',
      models: ['gpt-4o'],
    })
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Please enter the channel key'
    )
  })

  test('accepts a blank key on update because the stored secret is kept', () => {
    const schema = getChannelFormSchema(t, allowed, false)
    const result = schema.safeParse({
      type: 14,
      name: 'Anthropic resale',
      key: '',
      models: ['claude-sonnet-4'],
    })
    expect(result.success).toBe(true)
  })

  test('rejects a channel type outside the operator whitelist', () => {
    const schema = getChannelFormSchema(t, allowed, true)
    const result = schema.safeParse({
      type: 8,
      name: 'Custom upstream',
      key: 'sk-test',
      models: ['gpt-4o'],
    })
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Select a supported channel type'
    )
  })

  test('requires at least one model on the channel', () => {
    const schema = getChannelFormSchema(t, allowed, true)
    const result = schema.safeParse({
      type: 1,
      name: 'OpenAI resale',
      key: 'sk-test',
      models: [],
    })
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Please select at least one model'
    )
  })
})

describe('duration unit conversion', () => {
  test.each([
    ['seconds', 1],
    ['minutes', 60],
    ['hours', 3600],
    ['days', 86400],
  ])('converts %s into seconds', (unit, expected) => {
    expect(durationUnitSeconds(unit)).toBe(expected)
  })

  test('falls back to seconds for an unknown unit', () => {
    expect(durationUnitSeconds('fortnights')).toBe(1)
  })
})

describe('package parsing tolerates mode-specific omitted fields', () => {
  // The server omits the fields a mode does not use, so each package arrives with
  // only its own quantities. Requiring every field would reject a valid token or
  // time listing and blank the whole marketplace page.
  const listingWith = (pkg: unknown) => ({
    id: 1,
    seller_id: 2,
    channel_id: 3,
    title: 't',
    description: '',
    upstream_mode: 'official',
    status: 'active',
    fee_rate: 0,
    created_time: 0,
    updated_time: 0,
    models: [{ model: 'gpt-4o', input_price: 2, output_price: 8 }],
    packages: [pkg],
    stats: {},
  })

  test('a token package without quota or duration parses', () => {
    const parsed = publicListingSchema.parse(
      listingWith({
        id: 't1',
        mode: 'tokens',
        total_tokens: 100000,
        price: 500000,
      })
    )
    expect(parsed.packages[0].mode).toBe('tokens')
    expect(parsed.packages[0].total_tokens).toBe(100000)
    expect(parsed.packages[0].quota).toBe(0)
    expect(parsed.packages[0].duration_seconds).toBe(0)
  })

  test('a time package without quota or tokens parses', () => {
    const parsed = publicListingSchema.parse(
      listingWith({
        id: 'd1',
        mode: 'time',
        duration_seconds: 3600,
        price: 500000,
        max_requests_per_minute: 30,
        max_concurrency: 2,
      })
    )
    expect(parsed.packages[0].mode).toBe('time')
    expect(parsed.packages[0].duration_seconds).toBe(3600)
    expect(parsed.packages[0].total_tokens).toBe(0)
    expect(parsed.packages[0].max_concurrency).toBe(2)
  })

  test('a listing publishes the endpoints it can serve', () => {
    const parsed = publicListingSchema.parse({
      ...listingWith({
        id: 't1',
        mode: 'tokens',
        total_tokens: 1000,
        price: 10,
      }),
      endpoints: [
        { endpoint: 'chat_completions', modes: ['quota', 'tokens', 'time'] },
        {
          endpoint: 'images',
          modes: ['quota', 'time'],
          reason: 'no token meter',
        },
      ],
    })
    expect(parsed.endpoints).toHaveLength(2)
    const images = parsed.endpoints?.find((e) => e.endpoint === 'images')
    expect(images?.modes).not.toContain('tokens')
  })

  test('a response without endpoints still parses', () => {
    // An older server does not send the field; the UI hides the section rather than
    // failing to render the whole listing.
    const parsed = publicListingSchema.parse(
      listingWith({ id: 'q1', quota: 100, duration_seconds: 60, price: 10 })
    )
    expect(parsed.endpoints).toBeUndefined()
  })

  test('a legacy package with no mode parses as a quota package', () => {
    const parsed = publicListingSchema.parse(
      listingWith({
        id: 'q1',
        quota: 1000000,
        duration_seconds: 86400,
        price: 500000,
      })
    )
    expect(parsed.packages[0].mode).toBe('quota')
    expect(parsed.packages[0].quota).toBe(1000000)
  })
})
