import React, { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { KeyRound, Layers, RefreshCw, Sparkles } from 'lucide-react'

export type PlusValueCardContext =
  | 'catalog_update'
  | 'vault_limit'
  | 'plus_provider'
  | 'auto_sync'

export interface CloudPlusValueCardProps {
  context: PlusValueCardContext
  claimedDate?: string
  freeProviderCount: number
  totalProviderCount: number
  totalModelCount: number
  vaultFreeLimit: number
}

export const CloudPlusValueCard: React.FC<CloudPlusValueCardProps> = ({
  context,
  claimedDate,
  freeProviderCount,
  totalProviderCount,
  totalModelCount,
  vaultFreeLimit,
}) => {
  const { t } = useTranslation()

  const contextSubtitle = useMemo(() => {
    switch (context) {
      case 'catalog_update':
        return claimedDate
          ? t('cloud.plus_card_subtitle_claimed', { date: claimedDate })
          : t('cloud.plus_card_subtitle_update')
      case 'vault_limit':
        return t('cloud.plus_card_subtitle_vault', { limit: vaultFreeLimit })
      case 'plus_provider':
        return totalProviderCount > freeProviderCount
          ? t('cloud.plus_card_subtitle_providers', {
              freeCount: freeProviderCount,
              totalCount: totalProviderCount,
            })
          : t('cloud.plus_card_subtitle_providers_generic')
      case 'auto_sync':
        return t('cloud.plus_card_subtitle_auto_sync')
    }
  }, [context, claimedDate, vaultFreeLimit, totalProviderCount, freeProviderCount, t])

  const hasValidTotalProviders = totalProviderCount > freeProviderCount
  const catalogBenefitText =
    hasValidTotalProviders && totalModelCount > 0
      ? t('cloud.plus_card_benefit_catalog_full', {
          totalCount: totalProviderCount,
          modelCount: totalModelCount,
        })
      : hasValidTotalProviders
      ? t('cloud.plus_card_benefit_catalog_providers_only', {
          totalCount: totalProviderCount,
        })
      : t('cloud.plus_card_benefit_catalog_generic')

  return (
    <div
      data-testid="cloud-plus-value-card"
      className="rounded-xl border border-violet-200/80 bg-violet-50/50 px-3.5 py-2.5 space-y-2"
    >
      <div className="flex items-start justify-between gap-2 flex-wrap">
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex items-center gap-1.5 text-xs font-bold text-label-slate-900">
            <Sparkles className="w-3.5 h-3.5 text-label-violet-600 shrink-0" aria-hidden="true" />
            <span>{t('cloud.plus_card_title')}</span>
          </div>
          {contextSubtitle && (
            <p className="text-[11px] leading-snug text-label-slate-500">
              {contextSubtitle}
            </p>
          )}
        </div>
        <span className="shrink-0 inline-flex items-center px-2 py-0.5 rounded-full text-[10.5px] font-semibold bg-violet-100/90 text-label-violet-700 border border-violet-200/80 whitespace-nowrap">
          {t('cloud.plus_badge_one_time')}
        </span>
      </div>

      <ul className="space-y-1">
        <li className="flex items-start gap-2 text-[11.5px] leading-snug text-label-slate-800 font-medium">
          <Layers className="w-3.5 h-3.5 text-label-violet-600 shrink-0 mt-0.5" aria-hidden="true" />
          <span>{catalogBenefitText}</span>
        </li>
        <li className="flex items-start gap-2 text-[11.5px] leading-snug text-label-slate-700">
          <RefreshCw className="w-3.5 h-3.5 text-label-violet-600 shrink-0 mt-0.5" aria-hidden="true" />
          <span>{t('cloud.plus_card_benefit_daily_sync')}</span>
        </li>
        <li className="flex items-start gap-2 text-[11.5px] leading-snug text-label-slate-700">
          <KeyRound className="w-3.5 h-3.5 text-label-violet-600 shrink-0 mt-0.5" aria-hidden="true" />
          <span>{t('cloud.plus_card_benefit_vault')}</span>
        </li>
      </ul>

      <p className="pt-1.5 border-t border-violet-200/50 text-[10.5px] leading-snug text-label-slate-500">
        {t('cloud.plus_card_reassurance')}
      </p>
    </div>
  )
}
