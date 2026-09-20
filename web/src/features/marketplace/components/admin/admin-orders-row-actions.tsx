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
import { Undo2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { ORDER_STATUS } from '../../constants'
import type { MarketplaceOrder } from '../../types'
import { useAdminMarketplace } from './admin-marketplace-provider'

/** Administrator force-refund entry point for any open order. */
export function AdminOrdersRowActions(props: { row: Row<MarketplaceOrder> }) {
  const { t } = useTranslation()
  const { setOpen, setCurrentOrder } = useAdminMarketplace()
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
                setCurrentOrder(order)
                setOpen('refund-order')
              }}
              aria-label={t('Force refund')}
              className='text-destructive hover:text-destructive'
            />
          }
        >
          <Undo2 />
        </TooltipTrigger>
        <TooltipContent>{t('Force refund')}</TooltipContent>
      </Tooltip>
    </div>
  )
}
