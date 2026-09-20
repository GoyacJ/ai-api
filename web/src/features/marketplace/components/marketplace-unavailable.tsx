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
import { Store } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'

/**
 * The marketplace is off, not broken.
 *
 * Every marketplace route answers 404 while the operator switch is off, so the
 * pages render this state instead of an error.
 */
export function MarketplaceUnavailableState() {
  const { t } = useTranslation()
  return (
    <EmptyState
      icon={Store}
      title={t('Marketplace is unavailable')}
      description={t(
        'The token marketplace is currently disabled by the administrator.'
      )}
    />
  )
}
