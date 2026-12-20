/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
*/
import {
  ArrowRight01Icon,
  ArrowUpRight01Icon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { Link, useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { DEFAULT_LISTING_SORT } from '@/features/marketplace/constants'
import { usePackageDiscovery } from '@/features/package-marketplace/hooks/use-package-discovery'

import { HOME_CONTAINER_X, HOME_MAX_WIDTH } from '../constants'
import { MarketplaceHomeFooter } from './marketplace-home-footer'
import { MarketplaceHomeOffers } from './marketplace-home-offers'

const workflowNames = ['Claude Code', 'Cline', 'Cherry Studio', 'Open WebUI']

export function MarketplaceHome() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [sort, setSort] = useState(DEFAULT_LISTING_SORT)
  const query = usePackageDiscovery({ sort_by: sort, size: 3 })
  const items = query.data?.items ?? []

  const handleSearch = (model: string) => {
    void navigate({
      to: '/marketplace',
      search: { model: model || undefined, sort, page: 1 },
    })
  }

  return (
    <PublicLayout showMainContainer={false}>
      <div className='bg-background text-foreground min-h-svh overflow-hidden'>
        <main className='pt-16'>
          <section
            className={`mx-auto grid ${HOME_MAX_WIDTH} min-h-[520px] items-center gap-2 ${HOME_CONTAINER_X} py-10 md:min-h-[560px] md:grid-cols-[1.02fr_0.98fr] md:py-12`}
          >
            <div className='relative z-10 max-w-[690px] py-6 md:py-0'>
              <p
                aria-hidden='true'
                className='text-primary mb-7 flex items-center gap-4 text-[11px] font-semibold tracking-[0.22em] uppercase'
              >
                <span className='bg-primary h-px w-8' aria-hidden='true' />
                THE OPEN TOKEN MARKET
              </p>
              <h1 className='text-foreground max-w-[700px] font-sans text-[clamp(3rem,8.5vw,5.5rem)] leading-[0.98] font-extrabold tracking-[-0.06em]'>
                <span className='block'>{t('Let tokens')}</span>
                <span className='text-primary block'>{t('flow freely.')}</span>
              </h1>
              <p className='text-muted-foreground mt-7 max-w-[530px] text-[15px] leading-7 md:text-lg md:leading-8'>
                {t(
                  'Get the model service you need, and make your API available to more people.'
                )}
              </p>
              <div className='mt-7 flex flex-wrap items-center gap-6'>
                <Button
                  className='group h-[50px] w-[183px] justify-between rounded-md px-6 text-[15px]'
                  nativeButton={false}
                  render={<a href='#offers' />}
                >
                  {t('Explore the token market')}
                  <HugeiconsIcon
                    icon={ArrowUpRight01Icon}
                    className='size-[17px] transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5'
                    aria-hidden='true'
                  />
                </Button>
                <Button
                  variant='ghost'
                  className='text-foreground group h-12 px-1 text-sm hover:bg-transparent'
                  nativeButton={false}
                  render={<Link to='/marketplace/my/channels' />}
                >
                  {t('Become a seller')}
                  <HugeiconsIcon
                    icon={ArrowRight01Icon}
                    className='size-4 transition-transform group-hover:translate-x-0.5'
                    aria-hidden='true'
                  />
                </Button>
              </div>
              <div className='text-muted-foreground mt-7 text-xs tracking-wide'>
                {t('Personal listings · Flexible prices · Pay as you go')}
              </div>
            </div>

            <div className='relative flex min-h-[300px] items-center justify-center md:min-h-[430px]'>
              <p
                aria-hidden='true'
                className='text-muted-foreground border-border absolute top-0 right-0 z-10 border-l pl-4 text-[9px] leading-[1.8] tracking-[0.22em]'
              >
                <span className='block'>PEOPLE</span>
                <span className='block'>MODELS</span>
                <span className='block'>OPPORTUNITIES</span>
                <span className='block'>TOGETHER</span>
              </p>
              <img
                src='/marketplace-hero-sculpture.png'
                alt=''
                fetchPriority='high'
                className='w-[115%] max-w-none object-contain md:-translate-x-[15px] md:translate-y-0 md:scale-x-[1.02] md:scale-y-[1.05]'
              />
              <p
                aria-hidden='true'
                className='text-muted-foreground absolute right-0 bottom-3 flex items-center gap-3 text-[8px] leading-[1.8] tracking-[0.2em]'
              >
                <span className='text-right'>
                  A MORE
                  <br />
                  OPEN AI FUTURE
                </span>
                <span aria-hidden='true' className='bg-border h-px w-6' />
              </p>
            </div>
          </section>

          <section
            id='how-it-works'
            className='border-border bg-muted/30 border-y'
          >
            <div
              className={`mx-auto flex ${HOME_MAX_WIDTH} min-h-[66px] flex-col gap-4 ${HOME_CONTAINER_X} py-4 md:min-h-[65px] md:flex-row md:items-center md:gap-0 md:py-0`}
            >
              <p className='text-foreground shrink-0 pr-8 text-base font-semibold'>
                {t('Connect your apps')}
              </p>
              <div className='flex min-w-0 flex-1 flex-wrap items-center'>
                {workflowNames.map((name) => (
                  <span
                    key={name}
                    className='text-muted-foreground border-border min-w-1/2 border-l px-5 py-1 text-sm sm:min-w-0 sm:flex-1 sm:text-center'
                  >
                    {name}
                  </span>
                ))}
              </div>
            </div>
          </section>

          <MarketplaceHomeOffers
            items={items}
            sort={sort}
            isLoading={query.isLoading}
            isError={query.isError}
            error={query.error}
            onSortChange={setSort}
            onRetry={() => void query.refetch()}
            onSearch={handleSearch}
          />

          <section
            data-testid='sell-section'
            id='sell'
            className='bg-background text-foreground border-border relative isolate mx-5 my-10 min-h-[236px] scroll-mt-20 overflow-hidden rounded-lg border sm:mx-8 lg:mx-12'
          >
            <div
              className={`mx-auto flex ${HOME_MAX_WIDTH} min-h-[234px] flex-col gap-7 ${HOME_CONTAINER_X} py-8 md:flex-row md:items-center md:justify-between md:gap-10`}
            >
              <div className='relative z-10 max-w-[650px]'>
                <h2 className='font-sans text-[2rem] leading-[1.1] font-bold tracking-tight md:text-[2.625rem]'>
                  <span className='block'>{t('Your API,')}</span>
                  <span className='block'>
                    {t('can become a business, too.')}
                  </span>
                </h2>
                <p className='text-muted-foreground mt-5 max-w-2xl text-sm leading-7 md:text-base'>
                  {t(
                    'Connect a channel, set a package, and offer model access to those who need it.'
                  )}
                </p>
              </div>
              <div className='relative z-10 flex shrink-0 flex-col items-start gap-3'>
                <Button
                  className='h-14 w-[198px] justify-between rounded-md px-7 text-base'
                  nativeButton={false}
                  render={<Link to='/marketplace/my/channels' />}
                >
                  {t('Publish my service')}
                  <HugeiconsIcon
                    icon={ArrowUpRight01Icon}
                    className='size-[17px]'
                    aria-hidden='true'
                  />
                </Button>
                <span className='text-muted-foreground relative z-10 px-1 pr-4 text-xs'>
                  {t('Open to individuals and teams')}
                </span>
              </div>
              <div
                aria-hidden='true'
                className='pointer-events-none absolute top-0 right-0 -z-0 hidden h-[234px] w-[280px] overflow-hidden md:block'
              >
                <img
                  src='/marketplace-seller-lines-clean.png'
                  alt=''
                  className='size-full object-cover object-center opacity-50'
                />
              </div>
            </div>
          </section>
        </main>

        <MarketplaceHomeFooter />
      </div>
    </PublicLayout>
  )
}
