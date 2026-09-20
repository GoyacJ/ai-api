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
import { Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'

import { SellerChannelDeleteDialog } from './seller-channel-delete-dialog'
import { SellerChannelMutateDrawer } from './seller-channel-mutate-drawer'
import {
  SellerChannelsProvider,
  useSellerChannels,
} from './seller-channels-provider'
import { SellerChannelsTable } from './seller-channels-table'

export interface SellerChannelsPageProps {
  /** Whitelist from the operator marketplace settings. */
  allowedChannelTypes: { value: number; label: string }[]
  modelOptions: string[]
}

export function SellerChannelsPage(props: SellerChannelsPageProps) {
  return (
    <SellerChannelsProvider>
      <SellerChannelsContent {...props} />
    </SellerChannelsProvider>
  )
}

function SellerChannelsContent(props: SellerChannelsPageProps) {
  const { t } = useTranslation()
  const { open, setOpen, setCurrentRow } = useSellerChannels()

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          {t('My Channels')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            size='sm'
            onClick={() => {
              setCurrentRow(null)
              setOpen('create')
            }}
          >
            <Plus className='size-4' aria-hidden='true' />
            {t('Add channel')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <SellerChannelsTable />
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <SellerChannelMutateDrawer
        open={open === 'create' || open === 'update'}
        onOpenChange={(next) => !next && setOpen(null)}
        allowedChannelTypes={props.allowedChannelTypes}
        modelOptions={props.modelOptions}
      />
      <SellerChannelDeleteDialog />
    </>
  )
}
