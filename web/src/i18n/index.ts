import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import en from './locales/en.json';
import zh from './locales/zh.json';
import zhTW from './locales/zh-TW.json';
import ru from './locales/ru.json';
import fr from './locales/fr.json';
import pt from './locales/pt.json';
import es from './locales/es.json';
import ja from './locales/ja.json';
import tr from './locales/tr.json';
import de from './locales/de.json';
import nl from './locales/nl.json';
import id from './locales/id.json';
import fi from './locales/fi.json';

export const SUPPORTED_LANGUAGES = [
  { code: 'en', label: 'English', subLabel: 'EN', htmlLang: 'en', dateLocale: 'en-US' },
  { code: 'zh', label: '简体中文', subLabel: '简', htmlLang: 'zh-CN', dateLocale: 'zh-CN' },
  { code: 'zh-TW', label: '繁體中文', subLabel: '繁', htmlLang: 'zh-TW', dateLocale: 'zh-TW' },
  { code: 'ru', label: 'Русский', subLabel: 'RU', htmlLang: 'ru', dateLocale: 'ru-RU' },
  { code: 'fr', label: 'Français', subLabel: 'FR', htmlLang: 'fr', dateLocale: 'fr-FR' },
  { code: 'pt', label: 'Português', subLabel: 'PT', htmlLang: 'pt-BR', dateLocale: 'pt-BR' },
  { code: 'es', label: 'Español', subLabel: 'ES', htmlLang: 'es', dateLocale: 'es-ES' },
  { code: 'ja', label: '日本語', subLabel: 'JA', htmlLang: 'ja', dateLocale: 'ja-JP' },
  { code: 'tr', label: 'Türkçe', subLabel: 'TR', htmlLang: 'tr', dateLocale: 'tr-TR' },
  { code: 'de', label: 'Deutsch', subLabel: 'DE', htmlLang: 'de', dateLocale: 'de-DE' },
  { code: 'nl', label: 'Nederlands', subLabel: 'NL', htmlLang: 'nl', dateLocale: 'nl-NL' },
  { code: 'id', label: 'Bahasa Indonesia', subLabel: 'ID', htmlLang: 'id', dateLocale: 'id-ID' },
  { code: 'fi', label: 'Suomi', subLabel: 'FI', htmlLang: 'fi', dateLocale: 'fi-FI' },
] as const;

export type SupportedLanguage = (typeof SUPPORTED_LANGUAGES)[number]['code'];

export const isSupportedLanguage = (raw?: string | null): raw is SupportedLanguage =>
  SUPPORTED_LANGUAGES.some((item) => item.code === raw);

const matchLocaleTag = (raw?: string | null): SupportedLanguage | null => {
  const parts = (raw || '')
    .trim()
    .toLowerCase()
    .split(/[-_.]/)
    .filter(Boolean);
  if (parts.length === 0) return null;
  if (parts[0] === 'zh') {
    if (parts.slice(1).some((sub) => sub === 'tw' || sub === 'hk' || sub === 'mo' || sub === 'hant')) {
      return 'zh-TW';
    }
    return 'zh';
  }
  const matched = SUPPORTED_LANGUAGES.find((item) => item.code === parts[0]);
  return matched ? matched.code : null;
};

export const normalizeLanguage = (raw?: string | null): SupportedLanguage =>
  matchLocaleTag(raw) ?? 'en';

export const getHtmlLang = (lang?: string | null): string => {
  const code = normalizeLanguage(lang);
  return SUPPORTED_LANGUAGES.find((item) => item.code === code)?.htmlLang || 'en';
};

export const getDateLocale = (lang?: string | null): string => {
  const code = normalizeLanguage(lang);
  return SUPPORTED_LANGUAGES.find((item) => item.code === code)?.dateLocale || 'en-US';
};

const detectInitialLanguage = (): SupportedLanguage => {
  const stored = localStorage.getItem('language');
  if (stored) {
    const matched = matchLocaleTag(stored);
    if (matched) return matched;
  }
  if (typeof navigator !== 'undefined') {
    const candidates = Array.isArray(navigator.languages) && navigator.languages.length > 0
      ? navigator.languages
      : [navigator.language];
    for (const candidate of candidates) {
      const matched = matchLocaleTag(candidate);
      if (matched) return matched;
    }
  }
  return 'en';
};

const savedLng = detectInitialLanguage();
let userChangedLanguage = false;

i18n
  .use(initReactI18next)
  .init({
    resources: {
      en: { translation: en },
      zh: { translation: zh },
      'zh-TW': { translation: zhTW },
      ru: { translation: ru },
      fr: { translation: fr },
      pt: { translation: pt },
      es: { translation: es },
      ja: { translation: ja },
      tr: { translation: tr },
      de: { translation: de },
      nl: { translation: nl },
      id: { translation: id },
      fi: { translation: fi },
    },
    lng: savedLng,
    fallbackLng: 'en',
    interpolation: {
      escapeValue: false, // React already escapes values
    },
  });

// Sync html lang attribute
document.documentElement.lang = getHtmlLang(savedLng);

export const setLanguage = (lng: SupportedLanguage | string, syncBackend: boolean = true) => {
  const normalized = normalizeLanguage(lng);
  if (syncBackend) {
    userChangedLanguage = true;
  }
  localStorage.setItem('language', normalized);
  document.documentElement.lang = getHtmlLang(normalized);
  if (syncBackend) {
    fetch('/api/ui/settings', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ language: normalized }),
    }).catch(() => {});
  }
  return i18n.changeLanguage(normalized);
};

// Expose global setter for native tray language switching.
(window as any).__setLanguage = (lng: string) => {
  setLanguage(lng, false);
};

// Align initial language with backend tray setting so stale localStorage does not override it.
fetch('/api/ui/settings')
  .then((res) => res.json())
  .then((data) => {
    if (userChangedLanguage) return;
    if (data && isSupportedLanguage(data.language)) {
      if (normalizeLanguage(i18n.language) !== data.language || localStorage.getItem('language') !== data.language) {
        setLanguage(data.language, false);
      }
    }
  })
  .catch(() => {});

export default i18n;
