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

import type { SellerListing } from '../../types'

export type SellerListingsDialogType =
  | 'create'
  | 'update'
  | 'delete'
  | 'publish'
  | 'pause'

type SellerListingsContextType = {
  open: SellerListingsDialogType | null
  setOpen: (type: SellerListingsDialogType | null) => void
  currentRow: SellerListing | null
  setCurrentRow: React.Dispatch<React.SetStateAction<SellerListing | null>>
  refreshTrigger: number
  triggerRefresh: () => void
}

const SellerListingsContext =
  React.createContext<SellerListingsContextType | null>(null)

export function SellerListingsProvider(props: { children: React.ReactNode }) {
  const [open, setOpen] = useDialogState<SellerListingsDialogType>(null)
  const [currentRow, setCurrentRow] = useState<SellerListing | null>(null)
  const [refreshTrigger, setRefreshTrigger] = useState(0)

  const triggerRefresh = useCallback(
    () => setRefreshTrigger((previous) => previous + 1),
    []
  )

  return (
    <SellerListingsContext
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
    </SellerListingsContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export function useSellerListings(): SellerListingsContextType {
  const context = React.useContext(SellerListingsContext)
  if (!context) {
    throw new Error(
      'useSellerListings has to be used within <SellerListingsProvider>'
    )
  }
  return context
}
