import {
  marketplaceOrderSchema,
  type MarketplaceApiResponse,
} from '@/features/marketplace/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  packagePlanSchema,
  packageQuoteSchema,
  entitlementSchema,
  type PackagePlanInput,
  type PackageQuery,
  type PackagePage,
  type OwnedPackageChannel,
} from './types'

export const packageQueryKeys = {
  all: ['package-marketplace'] as const,
  owned: (userId: number | undefined) =>
    ['package-marketplace', 'owned', userId] as const,
  channels: (userId: number | undefined) =>
    ['package-marketplace', 'channels', userId] as const,
  entitlements: (userId: number | undefined) =>
    ['package-marketplace', 'entitlements', userId] as const,
  public: (params: PackageQuery = {}) =>
    ['package-marketplace', 'public', params] as const,
  detail: (id: number) => ['package-marketplace', 'detail', id] as const,
  quote: (userId: number | undefined, id: number) =>
    ['package-marketplace', 'quote', userId, id] as const,
}

async function readData<T>(
  request: Promise<{ data: MarketplaceApiResponse<T> }>
): Promise<T> {
  const body = requireServerSuccess((await request).data)
  if (body.data === undefined || body.data === null) {
    throw new Error('Failed to load data')
  }
  return body.data
}

export async function getPackagePlans(
  params: PackageQuery = {},
  owned = false
) {
  const data = await readData<PackagePage<unknown>>(
    api.get(owned ? '/api/user/plans' : '/api/marketplace/plans', { params })
  )
  return {
    ...data,
    items: (data.items ?? []).map((item) => packagePlanSchema.parse(item)),
  }
}

export async function getPackagePlan(id: number) {
  return packagePlanSchema.parse(
    await readData(api.get(`/api/marketplace/plans/${id}`))
  )
}

export async function savePackagePlan(input: PackagePlanInput, id?: number) {
  const request = id
    ? api.put(`/api/user/plans/${id}`, input)
    : api.post('/api/user/plans', input)
  return packagePlanSchema.parse(await readData(request))
}

export async function changePackagePublication(
  id: number,
  action:
    | 'publish'
    | 'unpublish'
    | 'archive'
    | 'stop'
    | 'resume'
    | 'submit_review',
  expectedVersion?: number
) {
  requireServerSuccess(
    (
      await api.post(
        `/api/user/plans/${id}/${action}`,
        expectedVersion === undefined
          ? {}
          : { expected_version: expectedVersion }
      )
    ).data
  )
}

export async function getOwnedPackageChannels(): Promise<
  OwnedPackageChannel[]
> {
  const channels: OwnedPackageChannel[] = []
  let page = 1
  while (true) {
    const data = await readData<PackagePage<OwnedPackageChannel>>(
      api.get('/api/user/channels/', { params: { p: page, size: 100 } })
    )
    const items = data.items ?? []
    channels.push(...items)
    if (items.length < 100 || channels.length >= data.total) return channels
    page += 1
  }
}

export async function quotePackagePlan(id: number) {
  return packageQuoteSchema.parse(
    await readData(api.post(`/api/marketplace/plans/${id}/quote`, {}))
  )
}

export interface PackagePurchaseRequest {
  plan_id: number
  quote_version: string
  idempotency_key: string
  consent: boolean
}
export async function purchasePackagePlan(input: PackagePurchaseRequest) {
  return marketplaceOrderSchema.parse(
    await readData(api.post('/api/user/marketplace/purchases', input))
  )
}

export async function getEntitlements(params: PackageQuery = {}) {
  const data = await readData<PackagePage<unknown>>(
    api.get('/api/user/entitlements', { params })
  )
  return {
    ...data,
    items: (data.items ?? []).map((item) => entitlementSchema.parse(item)),
  }
}

export async function getAdminPackagePlans(params: PackageQuery = {}) {
  const data = await readData<PackagePage<unknown>>(
    api.get('/api/marketplace/admin/plans', { params })
  )
  return {
    ...data,
    items: (data.items ?? []).map((item) => packagePlanSchema.parse(item)),
  }
}

export async function governPackagePlan(
  id: number,
  action: 'approve' | 'reject' | 'ban' | 'resume',
  expectedVersion: number
) {
  requireServerSuccess(
    (
      await api.post(`/api/marketplace/admin/plans/${id}/${action}`, {
        expected_version: expectedVersion,
      })
    ).data
  )
}
