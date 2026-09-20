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

import {
  formatBillingCurrencyFromUSD,
  getCurrencyLabel,
} from '@/lib/currency'

import type { MarketplaceModelPrice } from '../types'

/**
 * Model price table.
 *
 * Marketplace prices are USD per 1M tokens, so they always render as a
 * currency value (never as raw tokens) even when the operator displays quotas
 * in token units.
 */
export function ListingModelPriceTable(props: {
  models: MarketplaceModelPrice[]
}) {
  const { t } = useTranslation()
  const currencyLabel = getCurrencyLabel() === 'Tokens' ? 'USD' : getCurrencyLabel()

  if (props.models.length === 0) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('No models available')}
      </p>
    )
  }

  return (
    <div className='overflow-hidden rounded-lg border'>
      <table className='w-full text-sm'>
        <caption className='sr-only'>{t('Model pricing')}</caption>
        <thead className='bg-muted/40 text-muted-foreground text-xs'>
          <tr>
            <th scope='col' className='px-3 py-2 text-left font-medium'>
              {t('Model')}
            </th>
            <th scope='col' className='px-3 py-2 text-right font-medium'>
              {t('Input price')}
            </th>
            <th scope='col' className='px-3 py-2 text-right font-medium'>
              {t('Output price')}
            </th>
          </tr>
        </thead>
        <tbody>
          {props.models.map((item) => (
            <tr key={item.model} className='border-t'>
              <th
                scope='row'
                className='max-w-[16rem] truncate px-3 py-2 text-left font-mono text-xs font-normal'
              >
                {item.model}
              </th>
              <td className='px-3 py-2 text-right tabular-nums'>
                {formatBillingCurrencyFromUSD(item.input_price, {
                  digitsLarge: 4,
                  digitsSmall: 6,
                  abbreviate: false,
                })}
              </td>
              <td className='px-3 py-2 text-right tabular-nums'>
                {formatBillingCurrencyFromUSD(item.output_price, {
                  digitsLarge: 4,
                  digitsSmall: 6,
                  abbreviate: false,
                })}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className='text-muted-foreground border-t px-3 py-1.5 text-xs'>
        {t('{{currency}} / {{unit}} tokens', {
          currency: currencyLabel,
          unit: '1M',
        })}
      </p>
    </div>
  )
}
