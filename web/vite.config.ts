import { defineConfig } from 'vite';
import preact from '@preact/preset-vite';

export default defineConfig({
  plugins: [preact()],
  resolve: {
    alias: {
      react: 'preact/compat',
      'react-dom': 'preact/compat',
      'lucide-react': 'lucide-preact',
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
  server: {
    // Match the Go server's default port (internal/config.DefaultPort).
    proxy: {
      '/api': 'http://127.0.0.1:9003',
    },
  },
});