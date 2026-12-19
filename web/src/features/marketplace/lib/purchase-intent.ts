/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useAuthStore } from '@/stores/auth-store'

const STORAGE_PREFIX = 'marketplace.purchaseIntent'

interface StoredPurchaseIntent {
  userId: number
  listingId: number
  packageId: string
  key: string
}

function storageKey(userId: number, listingId: number, packageId: string) {
  return `${STORAGE_PREFIX}:${userId}:${listingId}:${packageId}`
}

function getSessionStorage(): Storage | null {
  try {
    return typeof window === 'undefined' ? null : window.sessionStorage
  } catch {
    return null
  }
}

export function restoreMarketplacePurchaseIntent(
  userId: number | undefined,
  listingId: number
): StoredPurchaseIntent | null {
  if (userId == null) return null
  const storage = getSessionStorage()
  if (!storage) return null

  const prefix = `${STORAGE_PREFIX}:${userId}:${listingId}:`
  try {
    for (let index = 0; index < storage.length; index++) {
      const key = storage.key(index)
      if (!key?.startsWith(prefix)) continue
      try {
        const intent = JSON.parse(
          storage.getItem(key) ?? ''
        ) as StoredPurchaseIntent
        if (
          intent.userId === userId &&
          intent.listingId === listingId &&
          typeof intent.packageId === 'string' &&
          typeof intent.key === 'string'
        ) {
          return intent
        }
      } catch {
        storage.removeItem(key)
      }
    }
  } catch {
    return null
  }
  return null
}

export function getMarketplacePurchaseIntent(
  userId: number | undefined,
  listingId: number,
  packageId: string
): StoredPurchaseIntent {
  const storage = getSessionStorage()
  const key = storageKey(userId ?? 0, listingId, packageId)
  if (storage) {
    try {
      const existing = JSON.parse(
        storage.getItem(key) ?? 'null'
      ) as StoredPurchaseIntent | null
      if (
        existing &&
        existing.userId === userId &&
        existing.listingId === listingId &&
        existing.packageId === packageId &&
        typeof existing.key === 'string'
      ) {
        return existing
      }
    } catch {
      try {
        storage.removeItem(key)
      } catch {
        // Session storage may be unavailable in restricted browser contexts.
      }
    }
  }

  const intent: StoredPurchaseIntent = {
    userId: userId ?? 0,
    listingId,
    packageId,
    key: crypto.randomUUID(),
  }
  if (storage && userId != null) {
    try {
      storage.setItem(key, JSON.stringify(intent))
    } catch {
      // The purchase still carries its key for this request if storage is blocked.
    }
  }
  return intent
}

export function clearMarketplacePurchaseIntent(intent: StoredPurchaseIntent) {
  try {
    getSessionStorage()?.removeItem(
      storageKey(intent.userId, intent.listingId, intent.packageId)
    )
  } catch {
    // A successful purchase must not fail because browser storage is restricted.
  }
}

function clearAllMarketplacePurchaseIntents() {
  const storage = getSessionStorage()
  if (!storage) return
  try {
    for (let index = storage.length - 1; index >= 0; index--) {
      const key = storage.key(index)
      if (key?.startsWith(`${STORAGE_PREFIX}:`)) storage.removeItem(key)
    }
  } catch {
    // The auth transition proceeds even if browser storage is restricted.
  }
}

useAuthStore.subscribe((state, previousState) => {
  const previousUserId = previousState.auth.user?.id
  if (previousUserId != null && previousUserId !== state.auth.user?.id) {
    clearAllMarketplacePurchaseIntents()
  }
})
