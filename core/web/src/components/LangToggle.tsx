import { useLang } from '../LangContext'

export default function LangToggle() {
  const { lang, toggle } = useLang()
  return (
    <button
      className="icon-btn"
      onClick={toggle}
      aria-label={lang === 'en' ? 'PT — Switch to Portuguese' : 'EN — Mudar para Inglês'}
      title={lang === 'en' ? 'PT — Switch to Portuguese' : 'EN — Mudar para Inglês'}
    >
      {lang === 'en' ? '🇧🇷 PT' : '🇺🇸 EN'}
    </button>
  )
}
