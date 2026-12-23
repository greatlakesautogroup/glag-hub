import { defineConfig } from "vite";
import { VitePWA } from "vite-plugin-pwa";

const api = "http://127.0.0.1:8080";
const proxy = { "/api": api, "/healthz": api };

function manualChunks(id: string) {
  if (!id.includes("/node_modules/")) return;
  return /node_modules\/(react|react-dom|scheduler)\//.test(id) ? "react" : "ui";
}

export default defineConfig({
  server: { proxy },
  preview: { proxy },
  build: { rollupOptions: { output: { manualChunks } } },
  esbuild: { jsx: "automatic" },
  plugins: [
    VitePWA({
      manifest: false,
      injectRegister: "script",
      workbox: {
        globPatterns: ["**/*.{html,js,css,svg,png,jpg,webp,webmanifest,woff2}"],
        navigateFallbackDenylist: [/^\/(?:api|healthz)(?:[/?]|$)/],
        runtimeCaching: [],
      },
    }),
  ],
});
