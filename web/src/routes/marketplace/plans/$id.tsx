import { createFileRoute } from '@tanstack/react-router'

import { PackagePlanDetail } from '@/features/package-marketplace/components/plan-discovery'

export const Route = createFileRoute('/marketplace/plans/$id')({
  component: PlanDetailPage,
})
function PlanDetailPage() {
  return <PackagePlanDetail id={Number(Route.useParams().id)} />
}
