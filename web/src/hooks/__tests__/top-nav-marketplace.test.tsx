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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { useTopNavLinks } from '../use-top-nav-links'

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset()
})

/**
 * Render the top nav for a status payload.
 *
 * `HeaderNavModules` is what the header editor writes; `marketplace_enabled`
 * is the marketplace's own operator switch and is reported separately.
 */
function navFor(status: Record<string, unknown>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], status)
  function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        {props.children}
      </QueryClientProvider>
    )
  }
  return renderHook(() => useTopNavLinks(), { wrapper: Wrapper })
}

const titles = (links: Array<{ title: string }>) => links.map((l) => l.title)

describe('package market top navigation entry', () => {
  it('shows the Package Market link when both the nav module and the marketplace switch are on', () => {
    const { result } = navFor({
      HeaderNavModules: JSON.stringify({ marketplace: { enabled: true } }),
      marketplace_enabled: true,
    })
    expect(titles(result.current)).toContain('Package Market')
    expect(result.current.find((l) => l.title === 'Package Market')?.href).toBe(
      '/marketplace'
    )
  })

  it('hides the Package Market link when the operator disables the nav module', () => {
    const { result } = navFor({
      HeaderNavModules: JSON.stringify({ marketplace: { enabled: false } }),
      marketplace_enabled: true,
    })
    expect(titles(result.current)).not.toContain('Package Market')
  })

  it('hides the Package Market link when the marketplace switch reports disabled', () => {
    const { result } = navFor({
      HeaderNavModules: JSON.stringify({ marketplace: { enabled: true } }),
      marketplace_enabled: false,
    })
    expect(titles(result.current)).not.toContain('Package Market')
  })

  it('keeps the Package Market link while the marketplace switch is absent', () => {
    // An older backend, or a status payload cached before the flag existed,
    // reports nothing — "unknown" must not hide the entry.
    const { result } = navFor({
      HeaderNavModules: JSON.stringify({ marketplace: { enabled: true } }),
    })
    expect(titles(result.current)).toContain('Package Market')
  })

  it('marks the Package Market link as auth-required when the module asks for it', () => {
    const { result } = navFor({
      HeaderNavModules: JSON.stringify({
        marketplace: { enabled: true, requireAuth: true },
      }),
      marketplace_enabled: true,
    })
    expect(
      result.current.find((l) => l.title === 'Package Market')?.requiresAuth
    ).toBe(true)
  })

  it('leaves the existing Home, Console, Model Square and Rankings entries intact', () => {
    const { result } = navFor({
      HeaderNavModules: JSON.stringify({
        marketplace: { enabled: true },
        pricing: { enabled: true },
        rankings: { enabled: true },
      }),
      marketplace_enabled: true,
    })
    const current = titles(result.current)
    expect(current).toContain('Home')
    expect(current).toContain('Console')
    expect(current).toContain('Model Square')
    expect(current).toContain('Rankings')
  })
})
