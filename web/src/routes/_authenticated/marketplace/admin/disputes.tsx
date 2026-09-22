/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
import { createFileRoute, redirect } from '@tanstack/react-router'
import z from 'zod'

import { AdminDisputesPage } from '@/features/marketplace'
import { getMarketplaceGateForGuard } from '@/features/marketplace/lib/marketplace-status'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

const disputeSearchSchema = z.object({
  page: z.number().optional().catch(1),
  pageSize: z.number().optional().catch(undefined),
  status: z.array(z.string()).optional().catch([]),
})

export const Route = createFileRoute('/_authenticated/marketplace/admin/disputes')({
  validateSearch: disputeSearchSchema,
  beforeLoad: async ({ context }) => {
    const { auth } = useAuthStore.getState()
    if (!auth.user || auth.user.role < ROLE.ADMIN) throw redirect({ to: '/403' })
    const gate = await getMarketplaceGateForGuard(context.queryClient)
    if (gate === 'disabled') throw redirect({ to: '/dashboard' })
  },
  component: AdminDisputesPage,
})
