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
import { useQuery } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getSellerChannels } from '../../api'
import { UNBOUNDED_LISTING_LIMITS, type ListingLimits } from '../../lib'
import { marketplaceQueryKeys } from '../../query-keys'
import { SellerListingActionDialogs } from './seller-listing-action-dialogs'
import { SellerListingMutateDrawer } from './seller-listing-mutate-drawer'
import { useSellerListings } from './seller-listings-provider'
import { SellerListingsTable } from './seller-listings-table'

/**
 * Fallback used only if a caller renders the body without resolved bounds.
 * Zero means "no configured limit" to the form schema, and the server remains
 * authoritative either way.
 */
const NO_LISTING_LIMITS: ListingLimits = UNBOUNDED_LISTING_LIMITS

export interface SellerListingsBodyProps {
  /**
   * Operator bounds the server enforces. Both callers resolve them from
   * `/api/status` through `useMarketplaceOperatorLimits`, because the values
   * are page-level and must not be re-fetched per body.
   */
  limits?: ListingLimits
  /**
   * Rendered inside the provider, above the table. The wallet uses it for the
   * "Create listing" button, which needs the listings dialog context.
   */
  header?: ReactNode
}

/**
 * The listings table plus the drawer and dialogs it needs — everything except
 * the page shell and dialog state.
 *
 * Split from the page because the wallet renders the same content inside a
 * tab, and `SectionPageLayout` renders its own `<Main>` and header: embedding
 * the page would double both. The caller owns the surrounding layout and the
 * `SellerListingsProvider`, so the "Create listing" action it renders
 * elsewhere shares the dialog state with this body.
 */
export function SellerListingsBody(props: SellerListingsBodyProps) {
  return <SellerListingsContent limits={props.limits} header={props.header} />
}

function SellerListingsContent(props: SellerListingsBodyProps) {
  const { open, setOpen, currentRow } = useSellerListings()
  // The drawer needs the seller's channels to pick a target and derive the
  // per-channel model list.
  const channelsQuery = useQuery({
    queryKey: marketplaceQueryKeys.sellerChannels(),
    queryFn: async () => requireServerSuccess(await getSellerChannels()),
    meta: { errorToast: false },
  })
  const channels = channelsQuery.data?.data ?? []

  return (
    // `h-full` keeps the table filling the content area in both hosts: the
    // standalone page's fixed-height content slot and the wallet's tab panel.
    <div className='flex h-full min-h-0 flex-col gap-3'>
      {props.header && <div className='shrink-0'>{props.header}</div>}
      <div className='min-h-0 flex-1'>
        <SellerListingsTable />
      </div>
      <SellerListingMutateDrawer
        open={open === 'create' || open === 'update'}
        onOpenChange={(next) => !next && setOpen(null)}
        currentRow={currentRow ?? undefined}
        // The row actions select a listing and open the drawer for 'update'. Without
        // this prop the drawer sees no currentRow, decides it is a create, and
        // submits a new listing instead of updating the selected one.
        channels={channels}
        limits={props.limits ?? NO_LISTING_LIMITS}
      />
      <SellerListingActionDialogs />
    </div>
  )
}

/**
 * "Create listing" trigger. Rendered in the page header on the standalone
 * route and in the tab header inside the wallet, so it must live inside
 * {@link SellerListingsProvider} either way.
 */
export function SellerListingsCreateAction() {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useSellerListings()
  const channelsQuery = useQuery({
    queryKey: marketplaceQueryKeys.sellerChannels(),
    queryFn: async () => requireServerSuccess(await getSellerChannels()),
    meta: { errorToast: false },
  })
  const channels = channelsQuery.data?.data ?? []

  return (
    <Button
      size='sm'
      disabled={channels.length === 0}
      onClick={() => {
        setCurrentRow(null)
        setOpen('create')
      }}
    >
      <Plus className='size-4' aria-hidden='true' />
      {t('Create listing')}
    </Button>
  )
}
