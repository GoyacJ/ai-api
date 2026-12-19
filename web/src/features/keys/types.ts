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
// API Key Schema & Types
// ============================================================================

// The unit a marketplace order is metered in. Rendering an amount for a token or
// time order would show "unlimited" and hide what the buyer actually bought.
export const marketplaceOrderSnapshotSchema = z.object({
  order_id: z.number(),
  mode: z.string(),
  total_tokens: z.number(),
  remaining_tokens: z.number(),
  used_tokens: z.number(),
  duration_seconds: z.number(),
  served_seconds: z.number(),
  remaining_seconds: z.number(),
  status: z.string(),
  expired_time: z.number(),
})

export type MarketplaceOrderSnapshot = z.infer<
  typeof marketplaceOrderSnapshotSchema
>

export const apiKeySchema = z.object({
  id: z.number(),
  name: z.string(),
  key: z.string(),
  status: z.number(), // 1: enabled, 2: disabled, 3: expired, 4: exhausted
  remain_quota: z.number(),
  used_quota: z.number(),
  unlimited_quota: z.boolean(),
  expired_time: z.number(), // -1 for never expires
  created_time: z.number(),
  accessed_time: z.number(),
  group: z.string().nullish().default(''),
  auto_groups: z.array(z.string()).nullish().default(null),
  cross_group_retry: z
    .preprocess((v) => {
      if (v === 1) return true
      if (v === 0) return false
      return v
    }, z.boolean())
    .optional()
    .default(false),
  model_limits_enabled: z.boolean(),
  model_limits: z.string().nullish().default(''),
  allow_ips: z.string().nullish().default(''),
  // Marketplace tokens are minted by an order: the platform owns their group,
  // quota, expiry and model limits, so the list renders them read-only (D4).
  // Both fields are optional because older API responses omit them.
  marketplace_token: z.boolean().optional(),
  // Order that minted the token, used to link the read-only row to its order.
  marketplace_order_id: z.number().optional(),
  // Route source of an ordinary token: '' / 'platform' serves platform channels,
  // 'owned' serves only the caller's own channels. Optional so existing fixtures
  // and older API responses stay valid.
  route_scope: z.string().nullish().optional(),
  // New owned tokens pin one personal channel; legacy responses can omit it.
  owned_channel_id: z.number().int().nonnegative().nullish().optional(),
  // Retained only for existing group-routed owned tokens.
  owned_group: z.string().nullish().optional(),
  // Marketplace metering snapshot for the order that minted this token. The
  // token's own quota fields carry no meaning for tokens/time orders, so the
  // list must render this instead of an amount.
  marketplace_order: marketplaceOrderSnapshotSchema.optional(),
})

export type ApiKey = z.infer<typeof apiKeySchema>

// ============================================================================
// API Request/Response Types
// ============================================================================

export interface ApiResponse<T = unknown> {
  success: boolean
  message?: string
  data?: T
}

export interface GetApiKeysParams {
  p?: number
  size?: number
}

export interface GetApiKeysResponse {
  success: boolean
  message?: string
  data?: {
    items: ApiKey[]
    total: number
    page: number
    page_size: number
  }
}

export interface SearchApiKeysParams {
  keyword?: string
  token?: string
  p?: number
  size?: number
}

export interface ApiKeyFormData {
  name: string
  remain_quota: number
  expired_time: number
  unlimited_quota: boolean
  model_limits_enabled: boolean
  model_limits: string
  allow_ips: string
  group: string
  auto_groups: string[]
  cross_group_retry: boolean
  // Owned routing pins one personal channel; owned_group is legacy-only.
  route_scope: string
  owned_channel_id: number
  owned_group: string
}

export interface TokenAutoGroupsConfig {
  groups: string[]
  max_count: number
}

export interface TokenOwnedChannel {
  id: number
  name: string
}

export interface TokenOwnedChannelsPage {
  items: Array<
    TokenOwnedChannel & {
      owner_user_id: number
      resource_scope?: string | null
    }
  >
  total: number
  page_size: number
}

// ============================================================================
// Dialog Types
// ============================================================================

export type ApiKeysDialogType =
  | 'create'
  | 'update'
  | 'delete'
  | 'batch-delete'
  | 'cc-switch'
