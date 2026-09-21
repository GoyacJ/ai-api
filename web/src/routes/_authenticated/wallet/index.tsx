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
import { createFileRoute } from '@tanstack/react-router'
import { z } from 'zod'

import { Wallet } from '@/features/wallet'
import { WALLET_TABS, type WalletTab } from '@/features/wallet/lib/wallet-tabs'

/**
 * Wallet search state.
 *
 * `tab` keeps the in-page tab set shareable and survives a refresh; the order
 * fields are the marketplace token deep link (`?tab=orders&order=42`).
 */
const walletSearchSchema = z.object({
  show_history: z.boolean().optional(),
  tab: z.enum(WALLET_TABS).optional().catch(undefined),
  order: z.number().optional().catch(undefined),
  page: z.number().optional().catch(undefined),
  pageSize: z.number().optional().catch(undefined),
  status: z.array(z.string()).optional().catch([]),
})

export const Route = createFileRoute('/_authenticated/wallet/')({
  component: RouteComponent,
  validateSearch: walletSearchSchema,
})

function RouteComponent() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()

  return (
    <Wallet
      initialShowHistory={search.show_history}
      tab={search.tab}
      onTabChange={(tab: WalletTab) => {
        void navigate({
          search: (previous: Record<string, unknown>) => ({
            ...previous,
            tab,
          }),
        })
      }}
      ordersSearch={search}
      onOrdersSearchChange={(next) => {
        void navigate({
          search: (previous: Record<string, unknown>) => ({
            ...previous,
            ...next,
          }),
        })
      }}
    />
  )
}
