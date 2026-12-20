/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
*/
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { SystemBrand } from '@/components/layout'

import { HOME_CONTAINER_X, HOME_MAX_WIDTH } from '../constants'

export function MarketplaceHomeFooter() {
  const { t } = useTranslation()

  return (
    <footer
      className={`border-border text-muted-foreground mx-auto flex ${HOME_MAX_WIDTH} min-h-[142px] flex-col justify-center gap-6 border-t ${HOME_CONTAINER_X} py-8 text-xs sm:flex-row sm:items-center sm:justify-between`}
    >
      <div className='flex shrink-0 items-center gap-[52px]'>
        <div className='flex -translate-y-1 flex-col gap-3'>
          <SystemBrand variant='inline' />
          <span>{t('Open token marketplace')}</span>
        </div>
        <span aria-hidden='true' className='bg-border h-11 w-px' />
      </div>
      <nav
        className='text-foreground flex flex-wrap items-end justify-end gap-x-10 gap-y-4 text-right text-sm'
        aria-label={t('Footer navigation')}
      >
        <a className='hover:text-primary transition-colors' href='#offers'>
          {t('Billing rules')}
        </a>
        <Link
          className='hover:text-primary transition-colors'
          to='/marketplace'
        >
          {t('Refunds and disputes')}
        </Link>
        <a
          className='hover:text-primary transition-colors'
          href='#how-it-works'
        >
          {t('Integration guide')}
        </a>
        <span className='text-muted-foreground relative top-[7px] basis-full text-xs'>
          {t('Review package details before purchase.')}
        </span>
      </nav>
    </footer>
  )
}
