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
/**
 * Hierarchical query keys for the marketplace feature.
 *
 * Every mutation invalidates the narrowest list that can have changed plus the
 * detail entry it touched, so a publish or a price edit never forces an
 * unrelated admin table to refetch.
 */
export const marketplaceQueryKeys = {
  all: ['marketplace'] as const,

  publicListings: (params: Record<string, unknown> = {}) =>
    [...marketplaceQueryKeys.all, 'public-listings', params] as const,
  publicListing: (id: number) =>
    [...marketplaceQueryKeys.all, 'public-listing', id] as const,

  sellerChannels: () =>
    [...marketplaceQueryKeys.all, 'seller-channels'] as const,
  sellerListings: () =>
    [...marketplaceQueryKeys.all, 'seller-listings'] as const,
  sellerListing: (id: number) =>
    [...marketplaceQueryKeys.all, 'seller-listing', id] as const,

  buyerOrders: (params: Record<string, unknown> = {}) =>
    [...marketplaceQueryKeys.all, 'buyer-orders', params] as const,
  buyerOrder: (id: number) =>
    [...marketplaceQueryKeys.all, 'buyer-order', id] as const,

  ledger: (params: Record<string, unknown> = {}) =>
    [...marketplaceQueryKeys.all, 'ledger', params] as const,
  ledgerSummary: () =>
    [...marketplaceQueryKeys.all, 'ledger-summary'] as const,

  adminListings: (params: Record<string, unknown> = {}) =>
    [...marketplaceQueryKeys.all, 'admin-listings', params] as const,
  adminOrders: (params: Record<string, unknown> = {}) =>
    [...marketplaceQueryKeys.all, 'admin-orders', params] as const,
  adminDisputes: (params: Record<string, unknown> = {}) =>
    [...marketplaceQueryKeys.all, 'admin-disputes', params] as const,
  adminSettings: () =>
    [...marketplaceQueryKeys.all, 'admin-settings'] as const,
} as const
