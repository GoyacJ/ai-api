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
import { PackageMarketplace } from '@/features/package-marketplace/components/plan-discovery'

const listingSearchSchema = z.object({
  sort: z.string().optional().catch(undefined),
  model: z.string().optional().catch(undefined),
  page: z.number().optional().catch(1),
})

export const Route = createFileRoute('/marketplace/')({
  validateSearch: listingSearchSchema,
  // The marketplace is public, but its entries must disappear while the
  // operator switch is off, matching the other module gates. 'unknown' (status
  // unavailable) does not redirect: the page then renders its own disabled
  // state from the 404 the endpoints return.
  beforeLoad: async ({ context }) => {
    const gate = await getMarketplaceGateForGuard(context.queryClient)
    if (gate === 'disabled') {
      throw redirect({ to: '/' })
    }
  },
  component: PackageMarketplace,
})
