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
import React, { useCallback, useState } from 'react'

import useDialogState from '@/hooks/use-dialog'

import type { MarketplaceDispute, MarketplaceOrder, SellerListing } from '../../types'

export type AdminMarketplaceDialogType =
  | 'ban-listing'
  | 'approve-listing'
  | 'refund-order'
  | 'resolve-dispute'

type AdminMarketplaceContextType = {
  open: AdminMarketplaceDialogType | null
  setOpen: (type: AdminMarketplaceDialogType | null) => void
  currentListing: SellerListing | null
  setCurrentListing: React.Dispatch<React.SetStateAction<SellerListing | null>>
  currentOrder: MarketplaceOrder | null
  setCurrentOrder: React.Dispatch<React.SetStateAction<MarketplaceOrder | null>>
  currentDispute: MarketplaceDispute | null
  setCurrentDispute: React.Dispatch<React.SetStateAction<MarketplaceDispute | null>>
  refreshTrigger: number
  triggerRefresh: () => void
}

const AdminMarketplaceContext =
  React.createContext<AdminMarketplaceContextType | null>(null)

export function AdminMarketplaceProvider(props: { children: React.ReactNode }) {
  const [open, setOpen] = useDialogState<AdminMarketplaceDialogType>(null)
  const [currentListing, setCurrentListing] = useState<SellerListing | null>(
    null
  )
  const [currentOrder, setCurrentOrder] = useState<MarketplaceOrder | null>(null)
  const [currentDispute, setCurrentDispute] = useState<MarketplaceDispute | null>(null)
  const [refreshTrigger, setRefreshTrigger] = useState(0)

  const triggerRefresh = useCallback(
    () => setRefreshTrigger((previous) => previous + 1),
    []
  )

  return (
    <AdminMarketplaceContext
      value={{
        open,
        setOpen,
        currentListing,
        setCurrentListing,
        currentOrder,
        setCurrentOrder,
        currentDispute,
        setCurrentDispute,
        refreshTrigger,
        triggerRefresh,
      }}
    >
      {props.children}
    </AdminMarketplaceContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export function useAdminMarketplace(): AdminMarketplaceContextType {
  const context = React.useContext(AdminMarketplaceContext)
  if (!context) {
    throw new Error(
      'useAdminMarketplace has to be used within <AdminMarketplaceProvider>'
    )
  }
  return context
}
