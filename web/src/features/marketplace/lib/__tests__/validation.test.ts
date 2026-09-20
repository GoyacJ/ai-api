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

import {
  durationUnitSeconds,
  formValuesToListingInput,
  getChannelFormSchema,
  getListingFormSchema,
  type ListingFormValues,
  type ListingLimits,
} from '../validation'

const t = ((key: string) => key) as TFunction

const UNBOUNDED: ListingLimits = { maxQuota: 0, maxDurationSeconds: 0 }

function validListing(
  overrides: Partial<ListingFormValues> = {}
): ListingFormValues {
  return {
    channel_id: 3,
    title: 'Cheap tokens',
    description: 'Fast relay',
    models: [{ model: 'gpt-4o', input_price: 2.5, output_price: 10 }],
    packages: [
      {
        id: 'starter',
        quota: 10,
        duration_value: 30,
        duration_unit: 'days',
        price: 5,
      },
    ],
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
      maxQuota: 1_000,
      maxDurationSeconds: 0,
    })
    const result = schema.safeParse(
      validListing({
        packages: [
          {
            id: 'starter',
            quota: 1_001,
            duration_value: 30,
            duration_unit: 'days',
            price: 5,
          },
        ],
      })
    )
    expect(result.success).toBe(false)
    expect(JSON.stringify(result.error?.issues)).toContain(
      'Package quota exceeds the platform limit'
    )
  })

  test('rejects a package validity above the configured platform limit regardless of unit', () => {
    const schema = getListingFormSchema(t, {
      maxQuota: 0,
      maxDurationSeconds: 86_400,
    })
    // Two days in hours exceeds the one-day bound once converted.
    const result = schema.safeParse(
      validListing({
        packages: [
          {
            id: 'starter',
            quota: 10,
            duration_value: 48,
            duration_unit: 'hours',
            price: 5,
          },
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
          {
            id: 'starter',
            quota: 10,
            duration_value: 1,
            duration_unit: 'days',
            price: 5,
          },
          {
            id: 'starter',
            quota: 20,
            duration_value: 1,
            duration_unit: 'days',
            price: 9,
          },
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
          {
            id: 'starter',
            quota: 1,
            duration_value: 2,
            duration_unit: 'hours',
            price: 0.5,
          },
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
