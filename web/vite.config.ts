import { defineConfig, loadEnv } from 'vite'

// The dev page needs the token of `ARBOR_TOKEN=x arbor serve`. The proxy sets the Host to the target for the Host check.
export default defineConfig(({ mode }) => ({
  build: { outDir: 'dist', emptyOutDir: true, sourcemap: true, target: 'es2022' },
  server: { proxy: { '/v1': { target: 'http://127.0.0.1:7691', changeOrigin: true } } },
  plugins: [
    {
      name: 'arbor-dev-token',
      apply: 'serve',
      transformIndexHtml: () => [
        {
          tag: 'meta',
          attrs: { name: 'arbor-token', content: loadEnv(mode, '.', '').ARBOR_TOKEN ?? '' },
          injectTo: 'head' as const,
        },
      ],
    },
  ],
}))
