import { useTheme } from '../context/ThemeContext'
import { IconMoon, IconSun } from './icons'

export default function ThemeToggle() {
  const { theme, setTheme } = useTheme()

  return (
    <div className="theme-switch" role="group" aria-label="Tema">
      <button type="button" aria-pressed={theme === 'light'} onClick={() => setTheme('light')}>
        <IconSun size={14} />
        <span className="hidden sm:inline">Dia</span>
        <span className="sm:hidden sr-only">Dia</span>
      </button>
      <button type="button" aria-pressed={theme === 'dark'} onClick={() => setTheme('dark')}>
        <IconMoon size={14} />
        <span className="hidden sm:inline">Noite</span>
        <span className="sm:hidden sr-only">Noite</span>
      </button>
    </div>
  )
}
