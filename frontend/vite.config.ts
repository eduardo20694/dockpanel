import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// `vite build --mode demo` (npm run build:demo) makes the self-contained demo:
// the panel answers /api from sample data, so it runs on any static host.
export default defineConfig(({ mode }) => ({
  plugins: [react()],
  define: mode === 'demo' ? { 'import.meta.env.VITE_DEMO': JSON.stringify('1') } : {},
  server: {
    port: 5173,
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        // Keep the browser's Host (localhost:5173) so it matches the Origin
        // the backend checks on writes and WebSockets.
        changeOrigin: false,
        ws: true,
        cookieDomainRewrite: 'localhost',
      },
    },
  },
}))
