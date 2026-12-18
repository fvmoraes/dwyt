import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'
import type { Lang, Strings } from './i18n'
import { T } from './i18n'

interface LangCtx { lang: Lang; t: Strings; toggle: () => void }

const Ctx = createContext<LangCtx>({
  lang: 'en',
  t: T.en,
  toggle: () => {},
})

export function LangProvider({ children }: { children: ReactNode }) {
  const stored = localStorage.getItem('dwyt-lang') === 'pt' ? 'pt' : 'en'
  const [lang, setLang] = useState<Lang>(stored)
  useEffect(() => { document.documentElement.lang = lang === 'pt' ? 'pt-BR' : 'en' }, [lang])

  function toggle() {
    const next: Lang = lang === 'en' ? 'pt' : 'en'
    setLang(next)
    localStorage.setItem('dwyt-lang', next)
  }

  return <Ctx.Provider value={{ lang, t: T[lang], toggle }}>{children}</Ctx.Provider>
}

// eslint-disable-next-line react-refresh/only-export-components
export function useLang() { return useContext(Ctx) }
