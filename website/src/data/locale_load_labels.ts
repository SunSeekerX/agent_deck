import type { AppLocaleCode } from './locales_16'

export const LOCALE_LOAD_LABELS: Record<AppLocaleCode, { error: string; reload: string }> = {
  'zh-Hans': { error: '语言内容加载失败，请重新加载后再试。', reload: '重新加载' },
  en: { error: 'Language content could not be loaded. Reload the page and try again.', reload: 'Reload page' },
  'zh-Hant': { error: '語言內容載入失敗，請重新載入後再試。', reload: '重新載入' },
  ja: { error: '言語データを読み込めませんでした。ページを再読み込みしてください。', reload: '再読み込み' },
  ko: { error: '언어 내용을 불러오지 못했습니다. 페이지를 새로 고친 후 다시 시도하세요.', reload: '새로 고침' },
  de: { error: 'Sprachinhalte konnten nicht geladen werden. Laden Sie die Seite neu.', reload: 'Seite neu laden' },
  fr: { error: 'Impossible de charger cette langue. Rechargez la page et réessayez.', reload: 'Recharger la page' },
  es: { error: 'No se pudo cargar el idioma. Recarga la página e inténtalo de nuevo.', reload: 'Recargar página' },
  'pt-BR': { error: 'Não foi possível carregar o idioma. Recarregue a página e tente novamente.', reload: 'Recarregar página' },
  ru: { error: 'Не удалось загрузить язык. Обновите страницу и повторите попытку.', reload: 'Обновить страницу' },
  it: { error: 'Impossibile caricare la lingua. Ricarica la pagina e riprova.', reload: 'Ricarica pagina' },
  pl: { error: 'Nie można wczytać języka. Odśwież stronę i spróbuj ponownie.', reload: 'Odśwież stronę' },
  vi: { error: 'Không tải được ngôn ngữ. Hãy tải lại trang rồi thử lại.', reload: 'Tải lại trang' },
  id: { error: 'Konten bahasa gagal dimuat. Muat ulang halaman lalu coba lagi.', reload: 'Muat ulang halaman' },
  tr: { error: 'Dil içeriği yüklenemedi. Sayfayı yenileyip tekrar deneyin.', reload: 'Sayfayı yenile' },
  ar: { error: 'تعذر تحميل محتوى اللغة. أعد تحميل الصفحة وحاول مجدداً.', reload: 'إعادة تحميل الصفحة' },
}
