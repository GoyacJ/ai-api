import { createFileRoute } from '@tanstack/react-router'

import { Entitlements } from '@/features/package-marketplace/components/entitlements'

export const Route = createFileRoute('/_authenticated/entitlements/')({
  component: Entitlements,
})
