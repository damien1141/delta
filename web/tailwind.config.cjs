/** @type {import('tailwindcss').Config} */
module.exports = {
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  // data-theme on <html> drives the palette swap (see theme.ts), so the
  // dark: variant keys off the same attribute.
  darkMode: ['selector', '[data-theme="dark"]'],
  theme: {
    extend: {
      fontFamily: {
        sans: ['HarmonyOS Sans', 'Noto Sans SC', 'Noto Sans', 'Segoe UI', 'sans-serif'],
        serif: ['EB Garamond', 'Noto Serif SC', 'Songti SC', 'serif'],
        mono: ['JetBrains Mono', 'ui-monospace', 'SFMono-Regular', 'monospace'],
      },
      // Palette = CSS variables (styles.css :root / [data-theme="dark"]).
      // Every color is an "R G B" channel triple so the alpha modifier keeps
      // working in both themes.
      colors: {
        paper: 'rgb(var(--paper) / <alpha-value>)',
        'paper-card': 'rgb(var(--paper-card) / <alpha-value>)',
        'paper-sunk': 'rgb(var(--paper-sunk) / <alpha-value>)',
        ink: {
          DEFAULT: 'rgb(var(--ink) / <alpha-value>)',
          light: 'rgb(var(--ink-light) / <alpha-value>)',
          muted: 'rgb(var(--ink-muted) / <alpha-value>)',
        },
        seal: {
          DEFAULT: 'rgb(var(--seal) / <alpha-value>)',
          hover: 'rgb(var(--seal-hover) / <alpha-value>)',
          light: 'rgb(var(--seal-light) / <alpha-value>)',
        },
        cinnabar: 'rgb(var(--cinnabar) / <alpha-value>)',
        moss: 'rgb(var(--moss) / <alpha-value>)',
        hairline: 'rgb(var(--hairline) / <alpha-value>)',
        'on-seal': 'rgb(var(--on-seal) / <alpha-value>)',
      },
      borderRadius: {
        xs: '2px',
        sm: '3px',
        md: '4px',
        lg: '6px',
      },
      transitionDuration: {
        fast: '120ms',
      },
      keyframes: {
        'fade-in': { from: { opacity: '0' }, to: { opacity: '1' } },
        'pop-in': {
          from: { opacity: '0', transform: 'translateY(8px) scale(0.985)' },
          to: { opacity: '1', transform: 'translateY(0) scale(1)' },
        },
        'rise-in': {
          from: { opacity: '0', transform: 'translateY(16px)' },
          to: { opacity: '1', transform: 'translateY(0)' },
        },
        'slide-in-right': {
          from: { opacity: '0', transform: 'translateX(20px)' },
          to: { opacity: '1', transform: 'translateX(0)' },
        },
      },
      animation: {
        'fade-in': 'fade-in 180ms cubic-bezier(0.16, 1, 0.3, 1) both',
        'pop-in': 'pop-in 240ms cubic-bezier(0.16, 1, 0.3, 1) both',
        'rise-in': 'rise-in 480ms cubic-bezier(0.16, 1, 0.3, 1) both',
        'slide-in-right': 'slide-in-right 260ms cubic-bezier(0.16, 1, 0.3, 1) both',
      },
    },
  },
  plugins: [],
};