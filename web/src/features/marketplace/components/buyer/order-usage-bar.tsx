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

import { toIntlLocale } from '@/i18n/languages'

import {
  formatOrderQuantity,
  orderUsage,
  quantityUnitLabel,
} from '../../lib/format'
import type { MarketplaceOrder } from '../../types'

/**
 * Usage bar for one order.
 *
 * The quantity follows the order's mode: a legacy quota order shows remaining
 * quota, a token order shows remaining tokens, and a time order shows the
 * remaining validity. Each value is rendered by the formatter for its own unit,
 * so a token count is never shown as an amount of money.
 */
export function OrderUsageBar(props: { order: MarketplaceOrder }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const usage = orderUsage(props.order)
  const percent =
    usage.total > 0
      ? Math.min(100, Math.max(0, Math.round((usage.used / usage.total) * 100)))
      : 0
  return (
    <div className='space-y-1'>
      <div className='flex items-center justify-between gap-3 text-xs'>
        <span className='tabular-nums'>
          {formatOrderQuantity(usage.remain, usage.unit, t, locale)}
        </span>
        <span className='text-muted-foreground tabular-nums'>
          {formatOrderQuantity(usage.used, usage.unit, t, locale)} /{' '}
          {formatOrderQuantity(usage.total, usage.unit, t, locale)}
        </span>
      </div>
      <div
        role='progressbar'
        aria-valuenow={percent}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-label={t('{{unit}} usage', {
          unit: t(quantityUnitLabel(usage.unit)),
        })}
        className='bg-muted h-1.5 w-full overflow-hidden rounded-full'
      >
        <div
          className='bg-primary h-full rounded-full transition-all'
          style={{ width: `${percent}%` }}
        />
      </div>
    </div>
  )
}
