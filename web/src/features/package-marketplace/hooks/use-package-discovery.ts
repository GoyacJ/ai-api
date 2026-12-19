import { useQuery } from '@tanstack/react-query'

import { getPackagePlans, packageQueryKeys } from '../api'
import type { PackageQuery } from '../types'

export function usePackageDiscovery(params: PackageQuery = {}) {
  return useQuery({
    queryKey: packageQueryKeys.public(params),
    queryFn: () => getPackagePlans(params),
  })
}
