import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { PlanPurchase } from '../components/plan-purchase'
import { packagePlanSchema } from '../types'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []
const plan = packagePlanSchema.parse({
  id: 7,
  title: 'Seller quota',
  version: 1,
  mode: 'quota',
  price_amount: 2,
  currency: 'USD',
  models: ['gpt-4o'],
  endpoints: ['chat_completions'],
  total_amount: 500000,
  custom_seconds: 86400,
  risk_label: 'custom_upstream_risk',
})
const quote = {
  plan_id: 7,
  snapshot_version: 1,
  quote_version: 'v1',
  expires_at: Math.floor(Date.now() / 1000) + 300,
  paid_quota: 1000000,
  price_amount: 9,
  currency: 'USD',
  models: ['quoted-model'],
  endpoints: ['chat_completions', 'images'],
  risk_label: 'custom_upstream_risk',
  offer: {
    schema_version: 1,
    plan_id: 7,
    plan_version: 4,
    title: 'Quoted package title',
    description: 'Quoted package terms',
    seller_id: 44,
    seller_name: 'Quoted seller',
    price_amount: 9,
    currency: 'USD',
    paid_quota: 1000000,
    sale_price_source: 'plan_price',
    mode: 'quota',
    total_amount: 900000,
    total_tokens: 0,
    duration_seconds: 7200,
    max_requests_per_minute: 0,
    max_concurrency: 0,
    billing_multiplier: 2,
    models: ['quoted-model'],
    endpoints: ['chat_completions', 'images'],
    pricing_source: 'plan_model_prices',
    pricing_rule_version: 1,
    quota_per_unit: 500000,
    pricing_models: [
      {
        model: 'quoted-model',
        legacy_input_price: 2,
        legacy_output_price: 6,
      },
    ],
    risk_label: 'custom_upstream_risk',
    expires_at: 0,
    quote_version: 'v1',
  },
}
quote.offer.expires_at = quote.expires_at
function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <PlanPurchase plan={plan} onClose={() => undefined} />
      </QueryClientProvider>
    </I18nextProvider>
  )
}
beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 101, username: 'buyer', role: 1 })
  vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    if (url.endsWith('/quote')) return { data: { success: true, data: quote } }
    throw new Error('Connection lost')
  })
})
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

it('requires risk consent and supports keyboard confirmation without duplicate keys on failure', async () => {
  const user = userEvent.setup()
  mount()
  const confirm = await screen.findByRole('button', {
    name: 'Confirm purchase',
  })
  await screen.findByText(/Wallet charge/)
  expect(await screen.findByText('Quoted package title')).toBeInTheDocument()
  expect(screen.getByText('Quoted package terms')).toBeInTheDocument()
  expect(screen.getByText(/Quoted seller/)).toBeInTheDocument()
  expect(screen.getAllByText('quoted-model')).toHaveLength(2)
  expect(screen.getByText('chat_completions, images')).toBeInTheDocument()
  expect(screen.queryByText('Seller quota')).not.toBeInTheDocument()
  expect(
    screen.getByText(/Pricing after package multiplier/)
  ).toBeInTheDocument()
  expect(confirm).toBeDisabled()
  const consent = screen.getByRole('checkbox', {
    name: 'I understand the custom upstream risks',
  })
  consent.focus()
  await user.keyboard(' ')
  await waitFor(() => expect(confirm).toBeEnabled())
  confirm.focus()
  await user.keyboard('{Enter}')
  await screen.findByRole('alert')
  await user.click(confirm)
  await waitFor(() =>
    expect(
      vi
        .mocked(api.post)
        .mock.calls.filter(([url]) => String(url).endsWith('/purchases'))
    ).toHaveLength(2)
  )
  const requests = vi
    .mocked(api.post)
    .mock.calls.filter(([url]) => String(url).endsWith('/purchases'))
  expect(requests[0]?.[1]).toEqual(requests[1]?.[1])
  expect(requests[0]?.[1]).toMatchObject({
    plan_id: 7,
    quote_version: 'v1',
    consent: true,
  })
})

it('refreshes an expired quote and requires a new confirmation before purchasing', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 102, username: 'other-buyer', role: 1 })
  let quotes = 0
  vi.mocked(api.post).mockImplementation(async (url: string) => {
    if (url.endsWith('/quote')) {
      quotes += 1
      const quoteVersion = `v${quotes}`
      const expiresAt = quotes === 1 ? 1 : quote.expires_at
      return {
        data: {
          success: true,
          data: {
            ...quote,
            quote_version: quoteVersion,
            expires_at: expiresAt,
            offer: {
              ...quote.offer,
              quote_version: quoteVersion,
              expires_at: expiresAt,
            },
          },
        },
      }
    }
    throw new Error('Connection lost')
  })
  const user = userEvent.setup()
  mount()
  await screen.findByText(/Wallet charge/)
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))
  await screen.findByRole('status')
  expect(
    vi
      .mocked(api.post)
      .mock.calls.filter(([url]) => String(url).endsWith('/purchases'))
  ).toHaveLength(0)
  expect(screen.getByRole('checkbox')).not.toBeChecked()
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))
  await screen.findByRole('alert')
  expect(
    vi
      .mocked(api.post)
      .mock.calls.find(([url]) => String(url).endsWith('/purchases'))?.[1]
  ).toMatchObject({ quote_version: 'v2' })
})

it('refetches server version conflicts without silently buying a new quote', async () => {
  useAuthStore.getState().auth.setUser({ id: 103, username: 'buyer3', role: 1 })
  vi.mocked(api.post).mockImplementation(async (url: string) => {
    if (url.endsWith('/quote')) return { data: { success: true, data: quote } }
    return {
      data: {
        success: false,
        code: 'quote_version_conflict',
        message: 'Package quote changed or expired; request a new quote',
      },
    }
  })
  const user = userEvent.setup()
  mount()
  await screen.findByText(/Wallet charge/)
  await user.click(screen.getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Confirm purchase' }))
  await screen.findByRole('status')
  expect(
    vi
      .mocked(api.post)
      .mock.calls.filter(([url]) => String(url).endsWith('/quote'))
  ).toHaveLength(2)
  expect(screen.getByRole('checkbox')).not.toBeChecked()
})
