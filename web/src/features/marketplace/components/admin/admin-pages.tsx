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
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'

import { AdminListingsTable } from './admin-listings-table'
import { AdminMarketplaceDialogs } from './admin-marketplace-dialogs'
import { AdminMarketplaceProvider } from './admin-marketplace-provider'
import { AdminOrdersTable } from './admin-orders-table'
import { AdminDisputesTable } from './admin-disputes-table'

export function AdminListingsPage() {
  const { t } = useTranslation()
  return (
    <AdminMarketplaceProvider>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          {t('Listing management')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <AdminListingsTable />
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <AdminMarketplaceDialogs />
    </AdminMarketplaceProvider>
  )
}

export function AdminDisputesPage() {
  const { t } = useTranslation()
  return (
    <AdminMarketplaceProvider>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Complaint management')}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <AdminDisputesTable />
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <AdminMarketplaceDialogs />
    </AdminMarketplaceProvider>
  )
}

export function AdminOrdersPage() {
  const { t } = useTranslation()
  return (
    <AdminMarketplaceProvider>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          {t('Order management')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <AdminOrdersTable />
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <AdminMarketplaceDialogs />
    </AdminMarketplaceProvider>
  )
}
