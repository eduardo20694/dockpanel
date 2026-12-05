/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}'],
  theme: {
    extend: {
      colors: {
        base: 'var(--c-base)',
        surface: 'var(--c-surface)',
        panel: 'var(--c-panel)',
        panel2: 'var(--c-panel2)',
        elevated: 'var(--c-elevated)',
        border: 'var(--c-border)',
        'border-subtle': 'var(--c-border-subtle)',
        'border-strong': 'var(--c-border-strong)',
        overlay: 'var(--c-overlay)',
        'overlay-hover': 'var(--c-overlay-hover)',
        text: {
          DEFAULT: 'var(--c-text)',
          secondary: 'var(--c-text-secondary)',
          muted: 'var(--c-text-muted)',
          faint: 'var(--c-text-faint)',
        },
        brand: {
          DEFAULT: 'var(--c-accent)',
          light: 'var(--c-brand-text-strong)',
          dark: 'var(--c-brand-text)',
          glow: 'var(--c-accent-muted)',
        },
        accent: {
          DEFAULT: 'var(--c-accent)',
          hover: 'var(--c-brand-text-strong)',
          muted: 'var(--c-accent-muted)',
          border: 'var(--c-accent-border)',
        },
        success: {
          DEFAULT: 'var(--c-success)',
          muted: 'var(--c-success-muted)',
          border: 'var(--c-success-border)',
        },
        warning: {
          DEFAULT: 'var(--c-warning)',
          muted: 'var(--c-warning-muted)',
          border: 'var(--c-warning-border)',
        },
        danger: {
          DEFAULT: 'var(--c-danger)',
          muted: 'var(--c-danger-muted)',
          border: 'var(--c-danger-border)',
        },
      },
      fontFamily: {
        sans: ['Geist', 'Inter', 'ui-sans-serif', 'system-ui', 'sans-serif'],
        display: ['Geist', 'Inter', 'ui-sans-serif', 'system-ui', 'sans-serif'],
        mono: ['"Geist Mono"', 'ui-monospace', 'SFMono-Regular', 'Menlo', 'monospace'],
      },
      boxShadow: {
        glow: 'var(--c-shadow-glow)',
        'glow-sm': 'var(--c-shadow-glow-sm)',
        card: 'var(--c-shadow-card)',
        'card-hover': 'var(--c-shadow-card-hover)',
        elevated: 'var(--c-shadow-elevated)',
      },
      backgroundImage: {
        'gradient-brand': 'var(--c-grad-brand)',
        'gradient-brand-subtle': 'var(--c-gradient-brand-subtle)',
      },
      animation: {
        'fade-in': 'fadeIn 0.3s ease-out both',
        'slide-up': 'slideUp 0.45s cubic-bezier(0.16, 1, 0.3, 1) both',
        'pulse-soft': 'pulseSoft 2.4s ease-in-out infinite',
        'spin-slow': 'spin 2.4s linear infinite',
      },
      keyframes: {
        fadeIn: { '0%': { opacity: '0' }, '100%': { opacity: '1' } },
        slideUp: {
          '0%': { transform: 'translateY(8px)' },
          '100%': { transform: 'none' },
        },
        pulseSoft: {
          '0%, 100%': { opacity: '1' },
          '50%': { opacity: '0.45' },
        },
      },
    },
  },
  plugins: [],
}
