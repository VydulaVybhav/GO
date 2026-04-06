import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// In dev, proxy backend calls so the frontend never deals with CORS.
// In production, cmd/frontend/main.go proxies /k8s/* and /aws/* itself.
export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      '/k8s': { target: 'http://localhost:8081', rewrite: p => p.replace(/^\/k8s/, '') },
      '/aws':  { target: 'http://localhost:8082', rewrite: p => p.replace(/^\/aws/, '') },
    },
  },
})
