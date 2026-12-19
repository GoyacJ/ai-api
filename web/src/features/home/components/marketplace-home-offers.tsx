/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
*/
import { ArrowUpRight01Icon, Search01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { Link } from '@tanstack/react-router'
import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { isMarketplaceDisabledError } from '@/features/marketplace/api'
import { MarketplaceUnavailableState } from '@/features/marketplace/components/marketplace-unavailable'
import {
  LISTING_SORT_OPTIONS,
  PACKAGE_MODE,
  PACKAGE_MODE_CONFIG,
  resolvePackageMode,
} from '@/features/marketplace/constants'
import type { PackagePlan } from '@/features/package-marketplace/types'

import { MarketplaceOfferRow } from './marketplace-home-offer-row'

interface MarketplaceHomeOffersProps {
  items: PackagePlan[]
  sort: string
  isLoading: boolean
  isError: boolean
  error: unknown
  onSortChange: (sort: string) => void
  onRetry: () => void
  onSearch: (model: string) => void
}

export function MarketplaceHomeOffers(props: MarketplaceHomeOffersProps) {
  const { t } = useTranslation()
  const [model, setModel] = useState('')
  const [mode, setMode] = useState<string>('all')

  const filteredItems =
    mode === 'all'
      ? props.items
      : props.items.filter(
          (listing) => resolvePackageMode(listing.mode) === mode
        )

  const handleSearch = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    props.onSearch(model.trim())
  }

  return (
    <section
      id='offers'
      className='bg-background scroll-mt-20 py-10 md:pt-[34px] md:pb-12'
    >
      <div className='mx-auto max-w-[1440px] px-5 md:pr-[4.9%] md:pl-[5.2%] xl:px-16'>
        <div className='flex items-end justify-between gap-5'>
          <div>
            <h2 className='text-foreground font-sans text-4xl leading-[1.1] font-bold tracking-tight md:text-4xl'>
              {t('Find your next token supply.')}
            </h2>
            <p className='text-muted-foreground mt-2 text-base leading-6'>
              {t('Find services by model, then compare sellers.')}
            </p>
          </div>
          <Button
            variant='ghost'
            className='text-primary group hidden shrink-0 text-sm hover:bg-transparent md:inline-flex'
            nativeButton={false}
            render={<Link to='/marketplace' search={{ sort: props.sort }} />}
          >
            {t('Enter the full marketplace')}
            <HugeiconsIcon
              icon={ArrowUpRight01Icon}
              className='size-4'
              aria-hidden='true'
            />
          </Button>
        </div>

        <div className='border-border mt-[14px] flex flex-col items-stretch justify-between gap-4 border-b pb-3 md:flex-row md:items-end'>
          <div
            className='flex items-center gap-5 overflow-x-auto'
            role='group'
            aria-label={t('Filter offers')}
          >
            {[
              {
                value: 'all',
                label: 'All offers',
                accessibleLabel: 'All offers',
              },
              {
                value: PACKAGE_MODE.QUOTA,
                label: 'Quota',
                accessibleLabel: PACKAGE_MODE_CONFIG[PACKAGE_MODE.QUOTA].label,
              },
              {
                value: PACKAGE_MODE.TIME,
                label: 'Duration',
                accessibleLabel: PACKAGE_MODE_CONFIG[PACKAGE_MODE.TIME].label,
              },
            ].map((filter) => (
              <Button
                key={filter.value}
                variant='ghost'
                aria-pressed={mode === filter.value}
                aria-label={t(filter.accessibleLabel)}
                className={
                  mode === filter.value
                    ? 'border-primary text-primary h-10 shrink-0 rounded-none border-b-2 px-1 text-sm font-medium hover:bg-transparent'
                    : 'text-muted-foreground h-10 shrink-0 rounded-none border-b-2 border-transparent px-1 text-sm hover:bg-transparent'
                }
                onClick={() => setMode(filter.value)}
              >
                {t(filter.label)}
              </Button>
            ))}
          </div>

          <div className='flex items-center gap-3'>
            <form
              className='relative w-full sm:w-[248px]'
              onSubmit={handleSearch}
            >
              <label className='relative block'>
                <span className='sr-only'>{t('Search model or service')}</span>
                <HugeiconsIcon
                  icon={Search01Icon}
                  className='text-muted-foreground absolute top-1/2 left-3 size-[17px] -translate-y-1/2'
                  aria-hidden='true'
                />
                <Input
                  value={model}
                  onChange={(event) => setModel(event.target.value)}
                  placeholder={t('Search model or service')}
                  className='border-input bg-background h-10 rounded-md pl-10 text-sm shadow-none'
                />
              </label>
              <Button className='sr-only' type='submit'>
                {t('Search')}
              </Button>
            </form>
            <Select
              items={LISTING_SORT_OPTIONS.map((option) => ({
                value: option.value,
                label: t(option.label),
              }))}
              value={props.sort}
              onValueChange={(value) => {
                if (value !== null) props.onSortChange(value)
              }}
            >
              <SelectTrigger
                aria-label={t('Sort by')}
                className='h-10 w-[96px] border-0 bg-transparent shadow-none'
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {LISTING_SORT_OPTIONS.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {t(option.label)}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </div>
        </div>

        <div className='border-border text-muted-foreground mt-[10px] hidden grid-cols-[minmax(0,1.55fr)_minmax(125px,0.75fr)_minmax(150px,0.9fr)_minmax(110px,0.65fr)_minmax(100px,0.65fr)_40px] gap-6 border-b py-3 text-xs font-medium md:grid'>
          <span>{t('Model / service')}</span>
          <span>{t('Service source')}</span>
          <span>{t('Package')}</span>
          <span>{t('From')}</span>
          <span>{t('Completed orders')}</span>
          <span />
        </div>

        <MarketplaceHomeOffersBody
          items={filteredItems}
          mode={mode}
          isLoading={props.isLoading}
          isError={props.isError}
          error={props.error}
          onRetry={props.onRetry}
        />
      </div>
    </section>
  )
}

interface MarketplaceHomeOffersBodyProps {
  items: PackagePlan[]
  mode: string
  isLoading: boolean
  isError: boolean
  error: unknown
  onRetry: () => void
}

function MarketplaceHomeOffersBody(props: MarketplaceHomeOffersBodyProps) {
  const { t } = useTranslation()

  if (props.isError && isMarketplaceDisabledError(props.error)) {
    return <MarketplaceUnavailableState />
  }
  if (props.isError) {
    return (
      <ErrorState
        description={t('Failed to load data')}
        onRetry={props.onRetry}
      />
    )
  }
  if (props.isLoading) {
    return <LoadingState className='min-h-[300px]' message={t('Loading...')} />
  }
  if (props.items.length === 0) {
    return (
      <EmptyState
        className='min-h-[296px]'
        title={
          props.mode === 'all'
            ? t('No subscription plans yet')
            : t('No subscription plans yet')
        }
        description={
          props.mode === 'all'
            ? t('The latest public services will appear here.')
            : t(
                'No active listings match the current filters. Try a different model.'
              )
        }
      />
    )
  }

  return (
    <div className='divide-border divide-y'>
      {props.items.slice(0, 3).map((listing) => (
        <MarketplaceOfferRow
          key={listing.id}
          listing={listing}
          packageMode={props.mode}
        />
      ))}
    </div>
  )
}
