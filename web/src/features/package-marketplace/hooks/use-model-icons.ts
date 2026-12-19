import { useMemo } from 'react'

import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'

/**
 * Model name → LobeHub icon key, read from the public pricing catalogue.
 *
 * A package with no uploaded cover shows its models' icons, so the plan editor
 * and the buyer-facing card share this single source instead of each guessing
 * an icon from the model name.
 */
export function useModelIcons(): Record<string, string> {
  const { models } = usePricingData()
  return useMemo(() => {
    const icons: Record<string, string> = {}
    for (const model of models) {
      const icon = model.icon || model.vendor_icon
      if (icon) icons[model.model_name] = icon
    }
    return icons
  }, [models])
}
