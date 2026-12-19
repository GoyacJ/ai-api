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

import { apiKeySchema, type ApiKey } from '../../types'
import {
  getApiKeyFormDefaultValues,
  getApiKeyFormSchema,
  transformApiKeyToFormDefaults,
  transformFormDataToPayload,
} from '../api-key-form'

const t = ((key: string, options?: Record<string, unknown>) => {
  if (options?.max !== undefined) {
    return key.replace('{{max}}', String(options.max))
  }
  return key
}) as TFunction

const baseApiKey: ApiKey = {
  id: 1,
  name: 'test',
  key: 'sk-test',
  status: 1,
  remain_quota: 0,
  used_quota: 0,
  unlimited_quota: true,
  expired_time: -1,
  created_time: 1,
  accessed_time: 0,
  group: 'auto',
  auto_groups: null,
  cross_group_retry: true,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
}

describe('API key Auto group form mapping', () => {
  test('treats legacy token responses without auto_groups as inheritance', () => {
    const legacyApiKey: Record<string, unknown> = { ...baseApiKey }
    delete legacyApiKey.auto_groups

    expect(apiKeySchema.parse(legacyApiKey).auto_groups).toBe(null)
  })

  test('creates an Auto token that inherits the global order', () => {
    const defaults = getApiKeyFormDefaultValues(true)

    expect(defaults.group).toBe('auto')
    expect(defaults.auto_groups_mode).toBe('inherit')
    expect(defaults.auto_groups).toEqual([])
    expect(transformFormDataToPayload(defaults).auto_groups).toEqual([])
  })

  test('maps omitted, null, and empty snapshots to inheritance on edit', () => {
    const legacyApiKey: Record<string, unknown> = { ...baseApiKey }
    delete legacyApiKey.auto_groups
    const inheritedApiKeys = [
      apiKeySchema.parse(legacyApiKey),
      baseApiKey,
      { ...baseApiKey, auto_groups: [] },
    ]

    for (const apiKey of inheritedApiKeys) {
      const defaults = transformApiKeyToFormDefaults(
        apiKey,
        ['default', 'vip'],
        2
      )

      expect(defaults.auto_groups_mode).toBe('inherit')
      expect(defaults.auto_groups).toEqual([])
    }
  })

  test('filters a stored snapshot before applying a lowered limit', () => {
    const defaults = transformApiKeyToFormDefaults(
      {
        ...baseApiKey,
        auto_groups: ['revoked', 'vip', 'default'],
      },
      ['default', 'vip'],
      2
    )

    expect(defaults.auto_groups_mode).toBe('custom')
    expect(defaults.auto_groups).toEqual(['vip', 'default'])
  })

  test('keeps a fully filtered snapshot custom and rejects it until resolved', () => {
    const defaults = transformApiKeyToFormDefaults(
      { ...baseApiKey, auto_groups: ['revoked'] },
      ['default'],
      2
    )

    expect(defaults.auto_groups_mode).toBe('custom')
    expect(defaults.auto_groups).toEqual([])

    const result = getApiKeyFormSchema(t, 2).safeParse(defaults)
    expect(result.success).toBe(false)
    if (result.success) return
    expect(result.error.issues[0]?.path).toEqual(['auto_groups'])
    expect(result.error.issues[0]?.message).toBe(
      'Select at least one Auto group or restore global Auto.'
    )
  })

  test('submits a valid custom snapshot in its configured order', () => {
    const custom = {
      ...getApiKeyFormDefaultValues(true),
      auto_groups_mode: 'custom' as const,
      auto_groups: ['vip', 'default'],
    }

    expect(transformFormDataToPayload(custom).auto_groups).toEqual([
      'vip',
      'default',
    ])
  })

  test('submits an empty array for inheritance and for non-Auto groups', () => {
    const inherited = getApiKeyFormDefaultValues(true)
    expect(transformFormDataToPayload(inherited).auto_groups).toEqual([])

    const nonAuto = {
      ...inherited,
      group: 'default',
      auto_groups_mode: 'custom' as const,
      auto_groups: ['vip'],
    }
    expect(transformFormDataToPayload(nonAuto).auto_groups).toEqual([])
    expect(transformFormDataToPayload(nonAuto).cross_group_retry).toBe(false)
  })

  test('rejects snapshots over the configured limit', () => {
    const result = getApiKeyFormSchema(t, 1).safeParse({
      ...getApiKeyFormDefaultValues(true),
      name: 'limited token',
      auto_groups_mode: 'custom',
      auto_groups: ['default', 'vip'],
    })

    expect(result.success).toBe(false)
    if (result.success) return
    expect(result.error.issues[0]?.path[0]).toBe('auto_groups')
    expect(result.error.issues[0]?.message).toBe('Select at most 1 Auto groups')
  })

  test('rejects duplicate custom groups', () => {
    const result = getApiKeyFormSchema(t).safeParse({
      ...getApiKeyFormDefaultValues(true),
      name: 'duplicate token',
      auto_groups_mode: 'custom',
      auto_groups: ['vip', 'vip'],
    })

    expect(result.success).toBe(false)
    if (result.success) return
    expect(result.error.issues[0]?.message).toBe(
      'Auto groups must not contain duplicates'
    )
  })
})

describe('API key self-use routing form mapping', () => {
  // Legacy group-routed keys may retain their saved group without acquiring a
  // platform group, Auto order, or platform retry behaviour.
  test('preserves a legacy self-use group without platform routing fields', () => {
    const payload = transformFormDataToPayload({
      ...getApiKeyFormDefaultValues(false),
      name: 'self use',
      route_scope: 'owned',
      owned_group: 'my-group',
      group: 'auto',
      auto_groups_mode: 'custom',
      auto_groups: ['vip'],
      cross_group_retry: true,
    })

    expect(payload.route_scope).toBe('owned')
    expect(payload.owned_group).toBe('my-group')
    expect(payload.group).toBe('')
    expect(payload.auto_groups).toEqual([])
    expect(payload.cross_group_retry).toBe(false)
  })

  // Switching back to platform routing must drop the owned-only field so a later
  // scope switch cannot silently reuse a stale group.
  test('drops owned_group when the scope is platform', () => {
    const payload = transformFormDataToPayload({
      ...getApiKeyFormDefaultValues(false),
      name: 'platform',
      route_scope: 'platform',
      owned_group: 'my-group',
      group: 'default',
    })

    expect(payload.route_scope).toBe('platform')
    expect(payload.owned_group).toBe('')
    expect(payload.group).toBe('default')
  })

  // Reading a stored self-use token back into the form must preserve both fields,
  // otherwise editing the key would silently move it to platform routing.
  test('restores route_scope and owned_group from a stored token', () => {
    const defaults = transformApiKeyToFormDefaults({
      ...baseApiKey,
      route_scope: 'owned',
      owned_group: 'my-group',
    })

    expect(defaults.route_scope).toBe('owned')
    expect(defaults.owned_group).toBe('my-group')
  })

  test('treats a token without a stored scope as platform routing', () => {
    const defaults = transformApiKeyToFormDefaults({ ...baseApiKey })

    expect(defaults.route_scope).toBe('platform')
    expect(defaults.owned_group).toBe('')
  })

  test('requires a single channel for new owned tokens and rejects new group routing', () => {
    const schema = getApiKeyFormSchema(t)
    const values = {
      ...getApiKeyFormDefaultValues(false),
      name: 'self use',
      route_scope: 'owned',
      owned_group: 'my-group',
    }

    expect(schema.safeParse(values).success).toBe(false)
    expect(schema.safeParse({ ...values, owned_channel_id: 41 }).success).toBe(
      true
    )
    expect(schema.safeParse({ ...values, owned_channel_id: -1 }).success).toBe(
      false
    )
    expect(schema.safeParse({ ...values, owned_channel_id: 1.5 }).success).toBe(
      false
    )
  })

  test('allows only the original legacy group on edit and migrates it to a channel', () => {
    const legacy = {
      ...baseApiKey,
      route_scope: 'owned',
      owned_group: 'my-group',
    }
    const schema = getApiKeyFormSchema(t, 5, legacy)
    const defaults = transformApiKeyToFormDefaults(legacy)

    expect(schema.safeParse(defaults).success).toBe(true)
    expect(
      schema.safeParse({ ...defaults, owned_group: 'another-group' }).success
    ).toBe(false)
    const migrated = { ...defaults, owned_channel_id: 41 }
    expect(schema.safeParse(migrated).success).toBe(true)
    expect(transformFormDataToPayload(migrated)).toMatchObject({
      owned_channel_id: 41,
      owned_group: '',
      group: '',
      auto_groups: [],
      cross_group_retry: false,
    })
  })

  test('restores a saved single channel and clears both owned fields for platform payloads', () => {
    const defaults = transformApiKeyToFormDefaults({
      ...baseApiKey,
      route_scope: 'owned',
      owned_channel_id: 41,
    })
    expect(defaults.owned_channel_id).toBe(41)
    expect(
      transformFormDataToPayload({
        ...defaults,
        route_scope: 'platform',
        owned_group: 'old',
      })
    ).toMatchObject({
      owned_channel_id: 0,
      owned_group: '',
    })
  })
})
