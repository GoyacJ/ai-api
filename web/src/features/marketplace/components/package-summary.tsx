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

import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'

import {
  PACKAGE_MODE_CONFIG,
  PACKAGE_MODE,
  resolvePackageMode,
} from '../constants'
import { formatDurationSeconds, formatPackageQuantity } from '../lib/format'
import type { MarketplacePackage } from '../types'

/**
 * Package rendering, in one place.
 *
 * A package sells different units depending on its mode, and mixing them is the
 * failure this module exists to prevent: the quantity always goes through
 * `formatPackageQuantity`, which picks the formatter from the mode (quota units
 * for the legacy mode, token counts for token packages, durations for time
 * packages). Prices stay platform quota units and are rendered by the caller.
 */
export function PackageQuantity(props: {
  pkg: MarketplacePackage
  className?: string
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <span className={props.className}>
      {formatPackageQuantity(props.pkg, t, locale)}
    </span>
  )
}

/** Mode name, so the buyer can tell what the quantity is measured in. */
export function PackageModeBadge(props: {
  labelKey?: string
  mode: string | undefined
  className?: string
}) {
  const { t } = useTranslation()
  const config = PACKAGE_MODE_CONFIG[resolvePackageMode(props.mode)]
  return (
    <Badge variant='secondary' className={props.className}>
      {t(props.labelKey ?? config.label)}
    </Badge>
  )
}

/**
 * The terms attached to a package quantity: its validity, or the absence of one
 * for a token package, plus the per-order limits of a time package.
 */
export function PackageTerms(props: { pkg: MarketplacePackage }) {
  const { t } = useTranslation()
  const mode = resolvePackageMode(props.pkg.mode)

  if (mode === PACKAGE_MODE.TOKENS) {
    return (
      <span className='text-muted-foreground block text-xs'>
        {t('No expiry')}
      </span>
    )
  }

  return (
    <span className='text-muted-foreground block text-xs'>
      {t('Valid for {{duration}}', {
        duration: formatDurationSeconds(props.pkg.duration_seconds, t),
      })}
      {mode === PACKAGE_MODE.TIME && (
        <>
          {' · '}
          {t('{{rate}} requests/min, {{concurrency}} concurrent', {
            rate:
              props.pkg.max_requests_per_minute > 0
                ? props.pkg.max_requests_per_minute
                : t('Unlimited'),
            concurrency:
              props.pkg.max_concurrency > 0
                ? props.pkg.max_concurrency
                : t('Unlimited'),
          })}
          {' · '}
          {t('Running requests end when the validity period does')}
        </>
      )}
    </span>
  )
}
