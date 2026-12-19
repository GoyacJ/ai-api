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
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { formatCompactNumber, formatNumber, formatQuota } from '@/lib/format'

import type { PublicListing } from '../types'
import {
  PackageModeBadge,
  PackageQuantity,
  PackageTerms,
} from './package-summary'

/** Cheapest advertised package; `null` when the listing has no packages. */
function cheapestPackage(listing: PublicListing) {
  if (listing.packages.length === 0) return null
  return listing.packages.reduce((lowest, item) =>
    item.price < lowest.price ? item : lowest
  )
}

export function ListingCard(props: { listing: PublicListing }) {
  const { t } = useTranslation()
  const cheapest = cheapestPackage(props.listing)
  const detailLink = (
    <Link
      to='/marketplace/listings/$id'
      params={{ id: String(props.listing.id) }}
    />
  )

  return (
    <Card className='flex flex-col'>
      <CardHeader>
        <CardTitle className='line-clamp-2 text-base'>
          <Link
            to='/marketplace/listings/$id'
            params={{ id: String(props.listing.id) }}
            className='hover:underline'
          >
            {props.listing.title}
          </Link>
        </CardTitle>
      </CardHeader>
      <CardContent className='flex flex-1 flex-col gap-3'>
        {props.listing.description && (
          <p className='text-muted-foreground line-clamp-2 text-sm'>
            {props.listing.description}
          </p>
        )}
        <div className='flex flex-wrap gap-1'>
          <Badge
            variant={
              props.listing.upstream_mode === 'custom'
                ? 'destructive'
                : 'secondary'
            }
          >
            {props.listing.upstream_mode === 'custom'
              ? t('Custom upstream')
              : t('Official upstream')}
          </Badge>
          {props.listing.risk_label === 'custom_upstream_risk' && (
            <Badge variant='destructive'>{t('Risk warning')}</Badge>
          )}
          {props.listing.models.slice(0, 3).map((item) => (
            <Badge key={item.model} variant='secondary' className='font-mono'>
              {item.model}
            </Badge>
          ))}
          {props.listing.models.length > 3 && (
            <Badge variant='secondary'>
              {t('+{{count}} more', { count: props.listing.models.length - 3 })}
            </Badge>
          )}
        </div>
        <dl className='space-y-1 text-sm'>
          <div className='flex items-center justify-between gap-3'>
            <dt className='text-muted-foreground'>{t('Packages')}</dt>
            <dd className='tabular-nums'>{props.listing.packages.length}</dd>
          </div>
          {cheapest && (
            <>
              <div className='flex items-center justify-between gap-3'>
                <dt className='text-muted-foreground'>{t('From')}</dt>
                <dd className='font-semibold tabular-nums'>
                  {formatQuota(cheapest.price)}
                </dd>
              </div>
              <div className='flex items-center justify-between gap-3'>
                <dt className='text-muted-foreground'>
                  {t('Cheapest package')}
                </dt>
                <dd className='flex min-w-0 items-center gap-1.5'>
                  <PackageModeBadge mode={cheapest.mode} />
                  <PackageQuantity pkg={cheapest} className='tabular-nums' />
                </dd>
              </div>
              <div className='flex items-start justify-between gap-3'>
                <dt className='text-muted-foreground'>{t('Terms')}</dt>
                <dd className='text-end'>
                  <PackageTerms pkg={cheapest} />
                </dd>
              </div>
            </>
          )}
          <div className='flex items-center justify-between gap-3'>
            <dt className='text-muted-foreground'>{t('Completed orders')}</dt>
            <dd className='tabular-nums'>
              {formatCompactNumber(props.listing.stats.completed_orders)}
            </dd>
          </div>
          <div className='flex items-center justify-between gap-3'>
            <dt className='text-muted-foreground'>{t('Refund rate')}</dt>
            <dd className='tabular-nums'>
              {formatNumber(props.listing.stats.refund_rate * 100)}%
            </dd>
          </div>
        </dl>
        <div className='mt-auto'>
          <Button className='w-full' nativeButton={false} render={detailLink}>
            {t('View details')}
          </Button>
        </div>
      </CardContent>
    </Card>
  )
}
