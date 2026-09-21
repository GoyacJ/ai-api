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

import { MarketplaceSellerChannelsRoute } from '@/features/marketplace'
import { getMarketplaceGateForGuard } from '@/features/marketplace/lib/marketplace-status'

export const Route = createFileRoute(
  '/_authenticated/marketplace/my/channels'
)({
  // The marketplace vanishes while the operator switch is off. The orders,
  // listings and earnings pages that shared this guard moved into the wallet's
  // tabs (see lib/legacy-route.ts), so the guard is inlined here rather than
  // kept as an exported helper with a single caller.
  beforeLoad: async ({ context }) => {
    const gate = await getMarketplaceGateForGuard(context.queryClient)
    if (gate === 'disabled') {
      throw redirect({ to: '/dashboard' })
    }
  },
  component: MarketplaceSellerChannelsRoute,
})
