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

import type { MarketplaceOrder } from '../../types'

export type MarketplaceOrdersDialogType = 'refund' | 'dispute'

type MarketplaceOrdersContextType = {
  open: MarketplaceOrdersDialogType | null
  setOpen: (type: MarketplaceOrdersDialogType | null) => void
  currentRow: MarketplaceOrder | null
  setCurrentRow: React.Dispatch<React.SetStateAction<MarketplaceOrder | null>>
  refreshTrigger: number
  triggerRefresh: () => void
}

const MarketplaceOrdersContext =
  React.createContext<MarketplaceOrdersContextType | null>(null)

export function MarketplaceOrdersProvider(props: {
  children: React.ReactNode
}) {
  const [open, setOpen] = useDialogState<MarketplaceOrdersDialogType>(null)
  const [currentRow, setCurrentRow] = useState<MarketplaceOrder | null>(null)
  const [refreshTrigger, setRefreshTrigger] = useState(0)

  const triggerRefresh = useCallback(
    () => setRefreshTrigger((previous) => previous + 1),
    []
  )

  return (
    <MarketplaceOrdersContext
      value={{
        open,
        setOpen,
        currentRow,
        setCurrentRow,
        refreshTrigger,
        triggerRefresh,
      }}
    >
      {props.children}
    </MarketplaceOrdersContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export function useMarketplaceOrders(): MarketplaceOrdersContextType {
  const context = React.useContext(MarketplaceOrdersContext)
  if (!context) {
    throw new Error(
      'useMarketplaceOrders has to be used within <MarketplaceOrdersProvider>'
    )
  }
  return context
}
