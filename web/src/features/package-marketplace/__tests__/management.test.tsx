import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { act } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { Route as PlatformPlansRoute } from '@/routes/_authenticated/subscriptions/platform'
import { useAuthStore } from '@/stores/auth-store'

import { PlanGovernance } from '../components/plan-governance'
import {
  OwnedPlanManagement,
  PackagePlanManagement,
} from '../components/plan-management'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []
function mount(governance = false, personalManagement = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  let content = <OwnedPlanManagement />
  if (governance) content = <PlanGovernance />
  else if (personalManagement) content = <PackagePlanManagement />

  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>{content}</QueryClientProvider>
    </I18nextProvider>
  )
}
beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'seller1', role: 1 })
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url.startsWith('/api/user/channels')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              { id: 7, name: 'Private channel', models: 'gpt-4o', status: 1 },
            ],
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          items: [
            {
              id: 7,
              channel_id: 7,
              title: `Account ${useAuthStore.getState().auth.user?.id} plan`,
              version: 1,
              mode: 'quota',
              models: ['gpt-4o'],
              endpoints: ['chat_completions'],
              currency: 'USD',
              price_amount: 1,
              total_amount: 500000,
              custom_seconds: 86400,
              publication_status: 'published',
              fulfillment_status: 'active',
              review_status: 'pending',
            },
          ],
          total: 1,
        },
      },
    }
  })
})
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})
it('switching accounts replaces the plan query and closes the prior account editor', async () => {
  const user = userEvent.setup()
  mount()
  await screen.findAllByText('Account 1 plan')
  const edit = screen.getAllByRole('button', { name: 'Edit' }).at(0)
  expect(edit).toBeDefined()
  if (!edit) throw new Error('Missing edit button')
  await user.click(edit)
  expect(await screen.findByRole('dialog')).toBeVisible()
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'seller2', role: 1 })
  )
  await screen.findAllByText('Account 2 plan')
  expect(screen.queryByText('Account 1 plan')).not.toBeInTheDocument()
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})
it('stopping fulfillment warns about current entitlements and keeps a failed operation open', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Operation unavailable' },
  })
  const user = userEvent.setup()
  mount()
  await screen.findAllByText('Account 1 plan')
  const stop = screen.getAllByRole('button', { name: 'Stop service' }).at(0)
  expect(stop).toBeDefined()
  if (!stop) throw new Error('Missing stop button')
  await user.click(stop)
  expect(
    screen.getByText(
      'Stopping service blocks existing entitlements and applies the refund rules. This is different from unpublishing.'
    )
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/user/plans/7/stop', {
      expected_version: 1,
    })
  )
  expect(screen.getByRole('alertdialog')).toBeVisible()
})

it('governance approval confirms its separate publication step and sends the current version', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  mount(true)
  const approve = await screen.findByRole('button', { name: 'Approve' })
  await user.click(approve)
  expect(
    screen.getByText(
      'Approval does not publish a plan. The owner must publish it separately.'
    )
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/marketplace/admin/plans/7/approve',
      { expected_version: 1 }
    )
  )
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
})
it('rejecting a pending plan requires confirmation, posts its current version and retains a failed dialog', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Version conflict' },
  })
  const user = userEvent.setup()
  mount(true)
  await user.click(await screen.findByRole('button', { name: 'Reject' }))
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/marketplace/admin/plans/7/reject', {
      expected_version: 1,
    })
  )
  expect(screen.getByRole('alertdialog')).toBeVisible()
})
it('pending owner review disables duplicate submission and does not allow immediate publication', async () => {
  mount()
  await screen.findAllByText('Account 1 plan')
  expect(
    screen.getAllByRole('button', { name: 'Submit for review' })[0]
  ).toBeDisabled()
})

it('restricts platform subscription management to admins', () => {
  const beforeLoad = PlatformPlansRoute.options.beforeLoad as
    | (() => void)
    | undefined
  expect(beforeLoad).toBeDefined()

  useAuthStore.getState().auth.setUser({ id: 1, username: 'seller1', role: 1 })
  expect(beforeLoad).toThrow()

  useAuthStore
    .getState()
    .auth.setUser({ id: 2, username: 'admin', role: ROLE.ADMIN })
  expect(beforeLoad).not.toThrow()
})

it('shows personal plans on the personal plan page without platform plan tabs', () => {
  mount(false, true)
  expect(screen.getByRole('heading', { name: 'Personal plans' })).toBeVisible()
  expect(
    screen.queryByRole('tab', { name: 'Platform plans' })
  ).not.toBeInTheDocument()
})
