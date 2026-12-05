import { defineConfig } from 'vite';

export default defineConfig({
  server: {
    host: '127.0.0.1',
    proxy: { '/api': { target: process.env.NSB_API_PROXY || 'http://127.0.0.1:8480', changeOrigin: false } },
  },
  build: { target: 'es2022', sourcemap: false },
});
