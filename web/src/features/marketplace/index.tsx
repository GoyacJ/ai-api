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
import { AdminSettingsPage } from './components/admin/admin-settings-page'
import { AdminListingsPage, AdminOrdersPage } from './components/admin/admin-pages'
import { BuyerOrdersPage } from './components/buyer/buyer-orders-page'
import { MarketplaceListingDetail } from './components/marketplace-listing-detail'
import { MarketplacePublicListingsPage } from './components/marketplace-public-listings-page'
import { SellerChannelsPage } from './components/seller/seller-channels-page'
import { SellerLedgerPage } from './components/seller/seller-ledger-page'
import { SellerListingsPage } from './components/seller/seller-listings-page'
import {
  useChannelTypeLabel,
  useMarketplaceOperatorLimits,
} from './hooks/use-marketplace-operator-limits'
import { useMarketplaceChannelOptions } from './hooks/use-marketplace-channel-options'

export function MarketplacePublicListingsRoute() {
  return <MarketplacePublicListingsPage />
}

export function MarketplaceListingDetailRoute(props: { listingId: number }) {
  return <MarketplaceListingDetail listingId={props.listingId} />
}

export function MarketplaceBuyerOrdersRoute() {
  return <BuyerOrdersPage />
}

export function MarketplaceSellerChannelsRoute() {
  const labelForType = useChannelTypeLabel()
  const { channelTypeOptions, modelOptions } =
    useMarketplaceChannelOptions(labelForType)
  return (
    <SellerChannelsPage
      allowedChannelTypes={channelTypeOptions}
      modelOptions={modelOptions}
    />
  )
}

export function MarketplaceSellerListingsRoute() {
  const { limits } = useMarketplaceOperatorLimits()
  return (
    <SellerListingsPage
      limits={{
        maxQuota: limits.maxQuota,
        maxDurationSeconds: limits.maxDurationSeconds,
      }}
    />
  )
}

export function MarketplaceSellerLedgerRoute() {
  return <SellerLedgerPage />
}

export function MarketplaceAdminListingsRoute() {
  return <AdminListingsPage />
}

export function MarketplaceAdminOrdersRoute() {
  return <AdminOrdersPage />
}

export function MarketplaceAdminSettingsRoute() {
  const labelForType = useChannelTypeLabel()
  const { channelTypeOptions } = useMarketplaceChannelOptions(labelForType)
  return <AdminSettingsPage channelTypeOptions={channelTypeOptions} />
}
