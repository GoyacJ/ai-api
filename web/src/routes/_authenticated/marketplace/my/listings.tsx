import { createFileRoute, redirect } from '@tanstack/react-router'

export const Route = createFileRoute('/_authenticated/marketplace/my/listings')(
  {
    beforeLoad: () => {
      throw redirect({ to: '/subscriptions', replace: true })
    },
  }
)
