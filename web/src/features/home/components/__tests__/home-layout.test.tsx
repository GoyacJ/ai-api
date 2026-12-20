/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.
*/
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { HOME_CONTAINER_X, HOME_MAX_WIDTH } from '../../constants'
import { MarketplaceHomeOffers } from '../marketplace-home-offers'

vi.mock('@/features/package-marketplace/components/plan-summary', () => ({
  PlanSummary: () => <div data-testid='plan-summary' />,
}))

afterEach(() => {
  cleanup()
})

const offer = {
  id: 1,
  title: 'Sample supply',
  description: 'A sample package',
  mode: 'quota',
  price_amount: 1,
  currency: 'USD',
  total_amount: 100,
  total_tokens: 0,
  custom_seconds: 0,
  models: ['gpt-4o'],
  endpoints: ['chat_completions'],
  model_prices: [],
  sold_count: 0,
  quantity: 0,
} as never

test('home sections share one horizontal container rhythm', () => {
  expect(HOME_CONTAINER_X).toBe('px-5 sm:px-8 lg:px-12')
  expect(HOME_MAX_WIDTH).toBe('max-w-[1440px]')
})

test('offers table head exposes exactly three columns matching the row grid', async () => {
  const rootRoute = createRootRoute({
    component: () => (
      <MarketplaceHomeOffers
        items={[offer]}
        sort='sort_order'
        isLoading={false}
        isError={false}
        error={null}
        onSortChange={vi.fn()}
        onRetry={vi.fn()}
        onSearch={vi.fn()}
      />
    ),
  })
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  const { container } = render(<RouterProvider router={router} />)

  // The header is the only element with a column-template class holding three
  // tracks; assert the semantic column count rather than the whole class string.
  const head = (await screen.findByTestId('offers-table-head')) as HTMLElement
  expect(head).toBeTruthy()
  const template = [...head.classList].find((c) => c.startsWith('grid-cols-'))
  expect(template).toBeDefined()
  // Three tracks: 1fr, 2fr, auto — no leftover six-column legacy template.
  expect((template as string).match(/minmax\(0,/g)).toHaveLength(2)
  expect(template).toContain('auto')

  // The data row uses the same three-track grid.
  const row = container.querySelector('article.grid') as HTMLElement
  expect(row).toBeTruthy()
  const rowTemplate = [...row.classList].find((c) =>
    c.includes('md:grid-cols-')
  )
  expect(rowTemplate).toContain('1fr_2fr_auto')
})
