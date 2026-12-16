import type { TFunction } from 'i18next'

export function formatFreezeRemaining(remainingMs: number, t: TFunction): string {
  const totalMinutes = Math.max(1, Math.ceil(remainingMs / 60000))
  if (totalMinutes < 60) {
    return t('frozen.remaining_min', { minutes: totalMinutes })
  }
  const hours = Math.floor(totalMinutes / 60)
  const mins = totalMinutes % 60
  if (mins === 0) {
    return t('frozen.remaining_hr', { hours })
  }
  return t('frozen.remaining_hr_min', { hours, minutes: mins })
}

export function formatResumeClock(untilUnixMs?: number, t?: TFunction): string {
  if (!untilUnixMs || untilUnixMs <= 0) return ''
  const target = new Date(untilUnixMs)
  if (Number.isNaN(target.getTime())) return ''
  const now = new Date()
  const hh = String(target.getHours()).padStart(2, '0')
  const mm = String(target.getMinutes()).padStart(2, '0')
  const clock = `${hh}:${mm}`
  const isSameDay =
    target.getFullYear() === now.getFullYear() &&
    target.getMonth() === now.getMonth() &&
    target.getDate() === now.getDate()
  if (isSameDay || !t) return clock
  return t('frozen.tomorrow_clock', { time: clock })
}

export function getFreezeReasonLabel(reason: string | undefined, t: TFunction): string {
  switch (reason) {
    case 'daily_quota':
      return t('frozen.reason_daily_quota')
    case 'payment_required':
      return t('frozen.reason_payment_required')
    default:
      return t('frozen.reason_rate_limit')
  }
}
