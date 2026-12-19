/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
*/
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { PlanSummary } from '@/features/package-marketplace/components/plan-summary'
import type { PackagePlan } from '@/features/package-marketplace/types'

export function MarketplaceOfferRow(props: {
  listing: PackagePlan
  packageMode: string
}) {
  const { t } = useTranslation()
  return (
    <article className='grid gap-4 py-5 md:grid-cols-[1fr_2fr_auto] md:items-center'>
      <div className='min-w-0'>
        <h3 className='text-lg font-semibold break-words'>
          {props.listing.title}
        </h3>
        <p className='text-muted-foreground text-sm break-words'>
          {props.listing.description}
        </p>
      </div>
      <PlanSummary plan={props.listing} />
      <Button
        nativeButton={false}
        render={
          <Link
            to='/marketplace/plans/$id'
            params={{ id: String(props.listing.id) }}
          />
        }
      >
        {t('View details')}
      </Button>
    </article>
  )
}
