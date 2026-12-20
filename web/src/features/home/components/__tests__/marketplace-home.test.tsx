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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { MarketplaceHome } from '../marketplace-home'

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: {
      HeaderNavModules: {},
      marketplace_enabled: true,
      system_name: 'TokenUp',
    },
    loading: false,
    error: null,
  }),
}))

vi.mock('@/hooks/use-system-config', () => ({
  useSystemConfig: () => ({
    systemName: 'TokenUp',
    logo: '/logo.png',
    loading: false,
    logoLoaded: true,
  }),
}))

vi.mock('@/hooks/use-notifications', () => ({
  useNotifications: () => ({
    popoverOpen: false,
    setPopoverOpen: vi.fn(),
    unreadCount: 0,
    activeTab: 'notice',
    setActiveTab: vi.fn(),
    notice: '',
    announcements: [],
    loading: false,
  }),
}))

vi.mock('@/components/language-switcher', () => ({
  LanguageSwitcher: () => <button type='button' aria-label='Language' />,
}))

vi.mock('@/components/theme-switch', () => ({
  ThemeSwitch: () => <button type='button' aria-label='Theme' />,
}))

vi.mock('@/components/notification-popover', () => ({
  NotificationPopover: () => (
    <button type='button' aria-label='Notifications' />
  ),
}))

vi.mock('@/features/package-marketplace/hooks/use-package-discovery', () => ({
  usePackageDiscovery: () => ({
    data: { items: [] },
    isLoading: false,
    isError: false,
    error: null,
    refetch: vi.fn(),
  }),
}))

vi.mock('../marketplace-home-offers', () => ({
  MarketplaceHomeOffers: () => null,
}))

afterEach(() => {
  cleanup()
})

test('homepage uses the shared navigation and configured TokenUp brand', async () => {
  const rootRoute = createRootRoute({
    component: () => <MarketplaceHome />,
  })
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })

  render(<RouterProvider router={router} />)

  const banner = await screen.findByRole('banner')
  const mainNavigation = within(banner).getByRole('navigation', {
    name: 'Main navigation',
  })
  const nav = within(mainNavigation)

  expect(nav.getByText('TokenUp')).toBeInTheDocument()
  expect(screen.queryByText('New API')).not.toBeInTheDocument()
  expect(nav.getByRole('link', { name: 'Home' })).toHaveAttribute('href', '/')
  expect(nav.getByRole('link', { name: 'Console' })).toHaveAttribute(
    'href',
    '/dashboard'
  )
  expect(nav.getByRole('link', { name: 'Model Square' })).toHaveAttribute(
    'href',
    '/pricing'
  )
  expect(nav.getByRole('link', { name: 'Rankings' })).toHaveAttribute(
    'href',
    '/rankings'
  )
  expect(nav.getByRole('link', { name: 'Package Market' })).toHaveAttribute(
    'href',
    '/marketplace'
  )
  expect(nav.getByRole('link', { name: 'Docs' })).toHaveAttribute(
    'href',
    '/docs'
  )
  expect(nav.getByRole('link', { name: 'About' })).toHaveAttribute(
    'href',
    '/about'
  )

  const mobileMenu = screen.getByRole('button', {
    name: 'Toggle navigation menu',
  })
  expect(mobileMenu).toHaveAttribute('aria-expanded', 'false')
  expect(mobileMenu).toHaveAttribute(
    'aria-controls',
    'public-mobile-navigation'
  )

  fireEvent.click(mobileMenu)
  expect(mobileMenu).toHaveAttribute('aria-expanded', 'true')
})

test('seller callout uses the page background instead of a darker inverse surface', async () => {
  const rootRoute = createRootRoute({
    component: () => <MarketplaceHome />,
  })
  const router = createRouter({
    routeTree: rootRoute,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })

  render(<RouterProvider router={router} />)

  const sell = await screen.findByTestId('sell-section')
  const classes = [...sell.classList]
  expect(classes).toContain('bg-background')
  expect(classes.some((c) => c.includes('inverse-surface'))).toBe(false)
})
