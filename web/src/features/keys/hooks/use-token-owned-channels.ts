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
import { useQuery } from '@tanstack/react-query'

import { useAuthStore } from '@/stores/auth-store'

import { getTokenOwnedChannels } from '../api'

export function useTokenOwnedChannels(enabled: boolean) {
  const ownerId = useAuthStore((state) => state.auth.user?.id)
  return useQuery({
    queryKey: ['token-owned-channels', ownerId],
    queryFn: ({ signal }) => getTokenOwnedChannels(ownerId ?? 0, signal),
    enabled: enabled && ownerId !== undefined && ownerId > 0,
    staleTime: 0,
  })
}
