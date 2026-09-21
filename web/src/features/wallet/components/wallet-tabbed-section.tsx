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
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { BuyerOrdersBody } from '@/features/marketplace/components/buyer/buyer-orders-body'
import type { BuyerOrdersSearch } from '@/features/marketplace/components/buyer/buyer-orders-table'
import { SellerLedgerBody } from '@/features/marketplace/components/seller/seller-ledger-body'
import {
  SellerListingsBody,
  SellerListingsCreateAction,
} from '@/features/marketplace/components/seller/seller-listings-body'
import { SellerListingsProvider } from '@/features/marketplace/components/seller/seller-listings-provider'
import { useMarketplaceAvailability } from '@/features/marketplace/hooks/use-marketplace-availability'
import type { ListingLimits } from '@/features/marketplace/lib'
import type { WalletTab } from '@/features/wallet/lib/wallet-tabs'

export interface WalletTabbedSectionProps {
  /** Active tab, backed by the `?tab=` search parameter of the wallet route. */
  tab: WalletTab
  onTabChange: (tab: WalletTab) => void
  /** The top-up view the wallet already rendered. */
  overview: React.ReactNode
  /**
   * URL-backed orders state. The wallet is the canonical owner of the order
   * deep link, so it passes the search object and writer straight through.
   */
  ordersSearch?: BuyerOrdersSearch
  onOrdersSearchChange?: (next: BuyerOrdersSearch) => void
  /** Operator bounds resolved from `/api/status` by the wallet page. */
  limits: ListingLimits
}

/**
 * The wallet's in-page tab set.
 *
 * `overview` is the existing top-up content; the other three tabs render the
 * marketplace bodies that used to be standalone pages. Each body owns its own
 * providers and dialogs, and only one `SectionPageLayout` exists in the tree —
 * the wallet's — so no tab nests a second page header.
 */
export function WalletTabbedSection(props: WalletTabbedSectionProps) {
  const { t } = useTranslation()
  const availability = useMarketplaceAvailability()

  return (
    <Tabs
      value={props.tab}
      onValueChange={(value) => props.onTabChange(value as WalletTab)}
      className='h-full min-h-0'
    >
      <TabsList aria-label={t('Wallet sections')} className='shrink-0'>
        <TabsTrigger value='wallet'>{t('Wallet')}</TabsTrigger>
        <TabsTrigger value='orders'>{t('My Orders')}</TabsTrigger>
        <TabsTrigger value='listings'>{t('My Listings')}</TabsTrigger>
        <TabsTrigger value='earnings'>{t('Earnings')}</TabsTrigger>
      </TabsList>

      {/*
        Only the active panel is mounted. `DataTablePage` renders its pagination
        through `PageFooterPortal` into the wallet's single page footer, so two
        mounted tables would each append a pagination bar and the footer would
        show duplicates. Unmounting the inactive panels also avoids firing their
        queries (orders, listings, ledger) just because the wallet was opened.
      */}
      <TabsContent
        value='wallet'
        className='min-h-0 flex-1 overflow-y-auto'
      >
        {props.overview}
      </TabsContent>

      <TabsContent
        value='orders'
        className='flex min-h-0 flex-1 flex-col'
      >
        <BuyerOrdersBody
          search={props.ordersSearch}
          onSearchChange={props.onOrdersSearchChange}
        />
      </TabsContent>

      <TabsContent
        value='listings'
        className='flex min-h-0 flex-1 flex-col'
      >
        {availability.enabled && (
          // The provider wraps the tab so the create action and the drawer it
          // opens share the same dialog state, exactly as on the standalone page.
          <SellerListingsProvider>
            <SellerListingsBody
              limits={props.limits}
              header={<SellerListingsCreateAction />}
            />
          </SellerListingsProvider>
        )}
      </TabsContent>

      <TabsContent
        value='earnings'
        className='min-h-0 flex-1 overflow-y-auto'
      >
        <SellerLedgerBody />
      </TabsContent>
    </Tabs>
  )
}
