import React from 'react'
import { ExternalLink, Sparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api } from '../api'
import { AiStudioIcon, GroqIcon, NvidiaIcon, OpenRouterIcon } from './ProviderIcons'
import {
  FREE_STARTER_PROVIDERS,
  buildFreeLLMFreeKeysUrl,
  buildFreeLLMProviderQuickStartUrl,
  type FreeStarterProvider,
} from '../utils/freellm'

interface FreeProviderQuickBarProps {
  campaign: string
  compact?: boolean
  className?: string
}

const renderStarterIcon = (id: FreeStarterProvider['id']) => {
  switch (id) {
    case 'aistudio':
      return <AiStudioIcon className="w-3.5 h-3.5 shrink-0" />
    case 'groq':
      return <GroqIcon className="w-3.5 h-3.5 shrink-0" />
    case 'nvidia':
      return <NvidiaIcon className="w-3.5 h-3.5 shrink-0" />
    case 'openrouter':
      return <OpenRouterIcon className="w-3.5 h-3.5 shrink-0" />
  }
}

export const FreeProviderQuickBar: React.FC<FreeProviderQuickBarProps> = ({
  campaign,
  compact = false,
  className = '',
}) => {
  const { t } = useTranslation()

  return (
    <div
      className={`rounded-2xl border border-slate-200/80 bg-slate-50/75 dark:bg-white/[0.03] ${
        compact ? 'px-3.5 py-2.5' : 'px-4 py-3.5'
      } ${className}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2 mb-2.5">
        <div className="inline-flex items-center gap-1.5 text-xs font-medium text-label-slate-600">
          <Sparkles className="w-3.5 h-3.5 text-label-violet-500 shrink-0" />
          <span>{t('setup.try_free_providers_title')}</span>
        </div>
        <button
          type="button"
          onClick={() => void api.openExternal(buildFreeLLMFreeKeysUrl(campaign))}
          className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-700 hover:underline cursor-pointer"
        >
          <span>{t('setup.try_free_providers_more')}</span>
          <ExternalLink className="w-3 h-3 opacity-75" />
        </button>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        {FREE_STARTER_PROVIDERS.map((item) => (
          <button
            key={item.id}
            type="button"
            onClick={() => void api.openExternal(buildFreeLLMProviderQuickStartUrl(item.slug, campaign))}
            title={t('setup.try_free_provider_tip', { name: item.name })}
            className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl border border-slate-200/90 bg-panel hover:bg-violet-50/60 hover:border-violet-200 text-xs font-medium text-label-slate-700 hover:text-label-violet-700 transition-all cursor-pointer shadow-2xs active:scale-95"
          >
            {renderStarterIcon(item.id)}
            <span>{item.name}</span>
            <ExternalLink className="w-3 h-3 opacity-50" />
          </button>
        ))}
      </div>
    </div>
  )
}
