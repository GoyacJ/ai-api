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
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getSellerChannels } from '../../api'
import type { ListingLimits } from '../../lib'
import { marketplaceQueryKeys } from '../../query-keys'
import { SellerListingActionDialogs } from './seller-listing-action-dialogs'
import { SellerListingMutateDrawer } from './seller-listing-mutate-drawer'
import {
  SellerListingsProvider,
  useSellerListings,
} from './seller-listings-provider'
import { SellerListingsTable } from './seller-listings-table'

export interface SellerListingsPageProps {
  limits: ListingLimits
}

export function SellerListingsPage(props: SellerListingsPageProps) {
  return (
    <SellerListingsProvider>
      <SellerListingsContent limits={props.limits} />
    </SellerListingsProvider>
  )
}

function SellerListingsContent(props: SellerListingsPageProps) {
  const { t } = useTranslation()
  const { open, setOpen, setCurrentRow } = useSellerListings()

  // The drawer needs the seller's channels to pick a target and derive the
  // per-channel model list.
  const channelsQuery = useQuery({
    queryKey: marketplaceQueryKeys.sellerChannels(),
    queryFn: async () => requireServerSuccess(await getSellerChannels()),
    meta: { errorToast: false },
  })
  const channels = channelsQuery.data?.data ?? []

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          {t('My Listings')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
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
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <SellerListingsTable />
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <SellerListingMutateDrawer
        open={open === 'create' || open === 'update'}
        onOpenChange={(next) => !next && setOpen(null)}
        channels={channels}
        limits={props.limits}
      />
      <SellerListingActionDialogs />
    </>
  )
}
