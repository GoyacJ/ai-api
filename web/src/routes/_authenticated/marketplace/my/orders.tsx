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
import { createFileRoute, redirect } from '@tanstack/react-router'
import z from 'zod'

import { getMarketplaceGateForGuard } from '@/features/marketplace/lib/marketplace-status'

/**
 * Orders moved into the wallet's "My Orders" tab.
 *
 * The route stays so a bookmarked URL, and the deep link from a marketplace
 * token row, still land somewhere useful: the guard first applies the same
 * marketplace gate as before, then forwards every order parameter to the
 * wallet so the tab and the highlighted order are preserved.
 */
const orderSearchSchema = z.object({
  page: z.number().optional().catch(1),
  pageSize: z.number().optional().catch(undefined),
  filter: z.string().optional().catch(''),
  status: z.array(z.string()).optional().catch([]),
  // Deep link from a marketplace token row in the API key list.
  order: z.number().optional().catch(undefined),
})

export const Route = createFileRoute('/_authenticated/marketplace/my/orders')({
  validateSearch: orderSearchSchema,
  beforeLoad: async ({ context, search }) => {
    const gate = await getMarketplaceGateForGuard(context.queryClient)
    if (gate === 'disabled') {
      throw redirect({ to: '/dashboard' })
    }
    throw redirect({
      to: '/wallet',
      search: {
        tab: 'orders',
        order: search.order,
        page: search.page,
        pageSize: search.pageSize,
        status: search.status,
      },
    })
  },
})
