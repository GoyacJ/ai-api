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
import { ExternalLink, MessageSquareWarning, Undo2 } from 'lucide-react'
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

import { ORDER_STATUS } from '../../constants'
import type { MarketplaceOrder } from '../../types'
import { useMarketplaceOrders } from './buyer-orders-provider'

/**
 * Buyer row actions.
 *
 * Refunds are only granted while the listing is paused or banned, and the
 * public order payload does not expose the listing state, so the entry stays
 * available for open orders and the server remains the authority: its refusal
 * ("the listing is still serving") is surfaced verbatim by the error handler.
 */
export function DataTableRowActions(props: { row: Row<MarketplaceOrder> }) {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useMarketplaceOrders()
  const order = props.row.original
  const canRefund = order.status === ORDER_STATUS.ACTIVE

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              disabled={!canRefund}
              onClick={() => {
                setCurrentRow(order)
                setOpen('refund')
              }}
              aria-label={t('Refund')}
            />
          }
        >
          <Undo2 />
        </TooltipTrigger>
        <TooltipContent>{t('Refund')}</TooltipContent>
      </Tooltip>

      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              disabled={!canRefund}
              onClick={() => {
                setCurrentRow(order)
                setOpen('dispute')
              }}
              aria-label={t('Submit complaint')}
            />
          }
        >
          <MessageSquareWarning />
        </TooltipTrigger>
        <TooltipContent>{t('Submit complaint')}</TooltipContent>
      </Tooltip>

      <DataTableRowActionMenu ariaLabel={t('Open menu')} contentClassName='w-[200px]'>
        <DropdownMenuItem
          render={
            <Link
              to='/marketplace/listings/$id'
              params={{ id: String(order.listing_id) }}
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
          disabled={!canRefund}
          onClick={() => {
            setCurrentRow(order)
            setOpen('refund')
          }}
        >
          {t('Request refund')}
          <DropdownMenuShortcut>
            <Undo2 size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={!canRefund}
          onClick={() => {
            setCurrentRow(order)
            setOpen('dispute')
          }}
        >
          {t('Submit complaint')}
          <DropdownMenuShortcut>
            <MessageSquareWarning size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      </DataTableRowActionMenu>
    </div>
  )
}
