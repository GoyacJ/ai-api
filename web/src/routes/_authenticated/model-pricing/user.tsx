import { createFileRoute, lazyRouteComponent } from '@tanstack/react-router'

export const Route = createFileRoute('/_authenticated/model-pricing/user')({
  component: lazyRouteComponent(
    () => import('@/features/model-pricing/user-model-pricing-page'),
    'UserModelPricingPage'
  ),
})
