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
import type { Row } from '@tanstack/react-table'
import { Link } from '@tanstack/react-router'
import { Check, ExternalLink, ShieldBan } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { LISTING_STATUS } from '../../constants'
import type { SellerListing } from '../../types'
import { useAdminMarketplace } from './admin-marketplace-provider'

export function AdminListingsRowActions(props: { row: Row<SellerListing> }) {
  const { t } = useTranslation()
  const { setOpen, setCurrentListing } = useAdminMarketplace()
  const listing = props.row.original
  const alreadyBanned = listing.status === LISTING_STATUS.BANNED

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      {listing.status === LISTING_STATUS.PENDING_REVIEW && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                onClick={() => {
                  setCurrentListing(listing)
                  setOpen('approve-listing')
                }}
                aria-label={t('Approve')}
              />
            }
          >
            <Check />
          </TooltipTrigger>
          <TooltipContent>{t('Approve')}</TooltipContent>
        </Tooltip>
      )}
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              disabled={alreadyBanned}
              onClick={() => {
                setCurrentListing(listing)
                setOpen('ban-listing')
              }}
              aria-label={t('Ban')}
              className='text-destructive hover:text-destructive'
            />
          }
        >
          <ShieldBan />
        </TooltipTrigger>
        <TooltipContent>{t('Ban')}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              aria-label={t('View listing')}
              nativeButton={false}
              render={
                <Link
                  to='/marketplace/listings/$id'
                  params={{ id: String(listing.id) }}
                />
              }
            />
          }
        >
          <ExternalLink />
        </TooltipTrigger>
        <TooltipContent>{t('View listing')}</TooltipContent>
      </Tooltip>
    </div>
  )
}
