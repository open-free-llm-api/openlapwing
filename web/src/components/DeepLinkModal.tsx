import { ModalSurface } from './ModalSurface'
import React, { useState } from 'react'
import { Download, X, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { DeepLinkPending } from '../api'

interface DeepLinkModalProps {
  pending: DeepLinkPending | null
  onConfirm: (apiKey: string, accountId?: string) => Promise<void>
  onDismiss: () => Promise<void>
}

const needsCloudflareAccountId = (rawUrl?: string): boolean => {
  const u = (rawUrl || '').trim().toLowerCase()
  return (
    u.includes('api.cloudflare.com/client/v4/accounts/') &&
    (u.includes('{account_id}') || u.includes('%7baccount_id%7d') || u.includes('/accounts/account_id/'))
  )
}

export const DeepLinkModal: React.FC<DeepLinkModalProps> = ({
  pending,
  onConfirm,
  onDismiss,
}) => {
  const { t } = useTranslation()
  const [apiKey, setApiKey] = useState('')
  const [accountId, setAccountId] = useState('')
  const [submitting, setSubmitting] = useState(false)

  if (!pending) return null

  const requireCfAccountId = needsCloudflareAccountId(pending.base_url)
  const trimmedAccountId = accountId.trim()
  const previewBaseUrl =
    requireCfAccountId && trimmedAccountId
      ? `https://api.cloudflare.com/client/v4/accounts/${trimmedAccountId}/ai/v1`
      : pending.base_url

  const handleConfirm = async (e: React.FormEvent) => {
    e.preventDefault()
    if (submitting) return
    if (requireCfAccountId && !trimmedAccountId) return
    setSubmitting(true)
    try {
      await onConfirm(apiKey, requireCfAccountId ? trimmedAccountId : undefined)
      setApiKey('')
      setAccountId('')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <ModalSurface label={t('cloud.deeplink_title')} onDismiss={() => { if (!submitting) void onDismiss() }} dismissOnBackdrop={false}>
      <div className="w-[calc(100vw-2rem)] max-w-md bg-panel rounded-2xl border border-slate-200 shadow-2xl overflow-hidden animate-in fade-in zoom-in-95 duration-150">
        <div className="px-5 py-4 border-b border-slate-100 flex items-center justify-between">
          <div className="flex items-center gap-2.5">
            <div className="w-8 h-8 rounded-xl bg-violet-50 border border-violet-100 flex items-center justify-center text-label-violet-600">
              <Download className="w-4 h-4" />
            </div>
            <div>
              <h3 className="text-sm font-bold text-label-slate-900">{t('cloud.deeplink_title')}</h3>
              <p className="text-[11px] text-label-slate-500">{t('cloud.deeplink_subtitle')}</p>
            </div>
          </div>
          <button
            type="button"
            aria-label={t('common.close')}
            disabled={submitting}
            onClick={() => void onDismiss()}
            className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <form onSubmit={handleConfirm} className="p-5 space-y-4 text-xs">
          <div className="p-3.5 rounded-xl bg-slate-50 border border-slate-200/70 space-y-2">
            <div className="flex justify-between gap-2">
              <span className="text-label-slate-400">{t('providers.col_name')}</span>
              <span className="font-semibold text-label-slate-800">{pending.name}</span>
            </div>
            <div className="flex justify-between gap-2">
              <span className="text-label-slate-400">{t('providers.col_type')}</span>
              <span className="font-mono text-label-slate-700">{pending.provider_type}</span>
            </div>
            {previewBaseUrl && (
              <div className="flex justify-between gap-2">
                <span className="text-label-slate-400 shrink-0">Base URL</span>
                <span className="font-mono text-label-slate-600 break-all text-right" title={previewBaseUrl}>
                  {previewBaseUrl}
                </span>
              </div>
            )}
            {pending.models && pending.models.length > 0 && (
              <div className="flex justify-between gap-2">
                <span className="text-label-slate-400">{t('providers.col_models_count')}</span>
                <span className="font-medium text-label-slate-700">{pending.models.length}</span>
              </div>
            )}
          </div>

          {requireCfAccountId && (
            <div className="space-y-1.5">
              <label htmlFor="deeplink-cf-account-id" className="block text-[11px] font-semibold text-label-slate-700">
                {t('providers.cf_account_id_label')} <span className="text-label-rose-500">*</span>
              </label>
              <input
                id="deeplink-cf-account-id"
                type="text"
                value={accountId}
                onChange={(e) => setAccountId(e.target.value)}
                placeholder={t('providers.cf_account_id_placeholder')}
                className="w-full px-3 py-2 rounded-xl border border-slate-200 text-xs font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
              />
            </div>
          )}

          <div className="space-y-1.5">
            <label className="block text-[11px] font-semibold text-label-slate-700">
              API Key <span className="text-label-slate-400 font-normal">({t('cloud.deeplink_apikey_optional')})</span>
            </label>
            <input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder={pending.has_api_key ? t('cloud.deeplink_key_included') : "sk-..."}
              className="w-full px-3 py-2 rounded-xl border border-slate-200 text-xs font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
            />
          </div>

          <div className="flex items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={() => void onDismiss()}
              className="px-3.5 py-2 rounded-xl border border-slate-200 text-label-slate-600 hover:bg-slate-50 font-semibold cursor-pointer"
            >
              {t('common.cancel')}
            </button>
            <button
              type="submit"
              disabled={submitting || (requireCfAccountId && !trimmedAccountId)}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold shadow-xs disabled:opacity-60 cursor-pointer"
            >
              {submitting && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
              <span>{t('cloud.deeplink_confirm')}</span>
            </button>
          </div>
        </form>
      </div>
    </ModalSurface>
  )
}
