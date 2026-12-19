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

import { endpointLabel } from '../constants'
import type { MarketplaceEndpointEligibility } from '../types'

interface ListingEndpointEligibilityProps {
  /** The server-published eligibility list, in the same shape both pages receive. */
  endpoints: MarketplaceEndpointEligibility[]
}

/**
 * Lists the endpoints that cannot be sold in a token package.
 *
 * Both the seller building a listing and the buyer reading one need the same
 * warning: a token package is metered in tokens, so it only sells endpoints that
 * report a token count. Showing it in both places from one component keeps the
 * promise the server enforces and the text a user reads from drifting apart.
 */
export function ListingEndpointEligibility({
  endpoints,
}: ListingEndpointEligibilityProps) {
  const { t } = useTranslation()
  const tokensBlocked = endpoints.filter(
    (entry) => !entry.modes.includes('tokens')
  )
  if (tokensBlocked.length === 0) {
    return null
  }
  return (
    <div className='bg-muted/40 text-muted-foreground rounded-md border p-3 text-xs'>
      <p className='font-medium'>{t('Endpoints not sold in a token package')}</p>
      <p className='mt-1'>
        {tokensBlocked
          .map((entry) => t(endpointLabel(entry.endpoint)))
          .join(' · ')}
      </p>
      <p className='mt-1'>
        {t(
          'A token package is metered in tokens, so it only sells endpoints that report a token count. Time packages have no token limit and can sell these endpoints.'
        )}
      </p>
    </div>
  )
}
