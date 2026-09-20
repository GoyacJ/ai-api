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
import {
  ExternalLink,
  Pencil,
  Play,
  PowerOff,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { LISTING_STATUS } from '../../constants'
import type { SellerListing } from '../../types'
import { useSellerListings } from './seller-listings-provider'

export function SellerListingsRowActions(props: {
  row: Row<SellerListing>
}) {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useSellerListings()
  const listing = props.row.original
  const isActive = listing.status === LISTING_STATUS.ACTIVE
  const isBanned = listing.status === LISTING_STATUS.BANNED

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              disabled={isBanned}
              onClick={() => {
                setCurrentRow(listing)
                setOpen('update')
              }}
              aria-label={t('Edit')}
            />
          }
        >
          <Pencil />
        </TooltipTrigger>
        <TooltipContent>{t('Edit')}</TooltipContent>
      </Tooltip>

      {isActive ? (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                className='text-destructive hover:text-destructive'
                onClick={() => {
                  setCurrentRow(listing)
                  setOpen('pause')
                }}
                aria-label={t('Pause')}
              />
            }
          >
            <PowerOff />
          </TooltipTrigger>
          <TooltipContent>{t('Pause')}</TooltipContent>
        </Tooltip>
      ) : (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                className='text-success hover:text-success'
                disabled={isBanned}
                onClick={() => {
                  setCurrentRow(listing)
                  setOpen('publish')
                }}
                aria-label={t('Publish')}
              />
            }
          >
            <Play />
          </TooltipTrigger>
          <TooltipContent>{t('Publish')}</TooltipContent>
        </Tooltip>
      )}

      <DataTableRowActionMenu
        ariaLabel={t('Open menu')}
        contentClassName='w-[200px]'
      >
        <DropdownMenuItem
          render={
            <Link
              to='/marketplace/listings/$id'
              params={{ id: String(listing.id) }}
            />
          }
        >
          {t('View listing')}
          <DropdownMenuShortcut>
            <ExternalLink size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          disabled={isActive || isBanned}
          onClick={() => {
            setCurrentRow(listing)
            setOpen('publish')
          }}
        >
          {t('Publish')}
          <DropdownMenuShortcut>
            <Play size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
        <DropdownMenuItem
          onClick={() => {
            setCurrentRow(listing)
            setOpen('delete')
          }}
          className='text-destructive focus:text-destructive'
        >
          {t('Delete')}
          <DropdownMenuShortcut>
            <Trash2 size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      </DataTableRowActionMenu>
    </div>
  )
}
