import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vite';
import tailwindcss from '@tailwindcss/vite';

const dev = process.env.NODE_ENV === 'development';

export default defineConfig(({ mode }) => ({
  plugins: [
    tailwindcss(),
    sveltekit({
      paths: {
        base: dev ? '' : '/magic-string-that-we-replace-runtime-in-the-app',
      },
      adapter: adapter({ pages: 'build', assets: 'build', fallback: 'index.html' }),
    }),
  ],
  build: {
    minify: mode !== 'development',
    cssMinify: mode !== 'development',
    rolldownOptions: {
      checks: { pluginTimings: false },
    },
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:4433',
      '/static': 'http://127.0.0.1:4433',
      '/search': {
        target: 'http://127.0.0.1:4433',
        changeOrigin: true,
        ws: true,
        configure: (proxy) => {
          proxy.on('proxyReqWs', (proxyReq, req) => {
            const { host, origin } = req.headers;
            if (
              host &&
              /^(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/.test(host) &&
              origin === `http://${host}`
            ) {
              proxyReq.setHeader('Origin', 'http://127.0.0.1:4433');
            }
          });
        },
      },
    },
  },
}));
