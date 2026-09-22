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
import {
  AdminDisputesPage,
  AdminListingsPage,
  AdminOrdersPage,
} from './components/admin/admin-pages'
import { MarketplaceListingDetail } from './components/marketplace-listing-detail'
import { MarketplacePublicListingsPage } from './components/marketplace-public-listings-page'
import { SellerChannelsPage } from './components/seller/seller-channels-page'
import { useMarketplaceChannelOptions } from './hooks/use-marketplace-channel-options'
import { useChannelTypeLabel } from './hooks/use-marketplace-operator-limits'

export function MarketplacePublicListingsRoute() {
  return <MarketplacePublicListingsPage />
}

export function MarketplaceListingDetailRoute(props: { listingId: number }) {
  return <MarketplaceListingDetail listingId={props.listingId} />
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

export function MarketplaceAdminListingsRoute() {
  return <AdminListingsPage />
}

export function MarketplaceAdminOrdersRoute() {
  return <AdminOrdersPage />
}

export { AdminDisputesPage }

export function MarketplaceAdminDisputesRoute() {
  return <AdminDisputesPage />
}
