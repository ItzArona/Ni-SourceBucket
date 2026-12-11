import { defineConfig, type ProxyOptions } from "vite";

const apiTarget = process.env.NSB_API_PROXY || "http://127.0.0.1:8480";
const apiOrigin = process.env.NSB_API_ORIGIN || new URL(apiTarget).origin;

const apiProxy: ProxyOptions = {
  target: apiTarget,
  changeOrigin: false,
  configure(proxy) {
    proxy.on("proxyReq", (proxyReq) => {
      const origin = proxyReq.getHeader("origin");
      if (
        typeof origin === "string" &&
        /^http:\/\/(?:127\.0\.0\.1|localhost)(?::\d+)?$/i.test(origin)
      ) {
        proxyReq.setHeader("origin", apiOrigin);
      }
    });
  },
};

export default defineConfig({
  server: {
    host: "127.0.0.1",
    proxy: {
      "/api": apiProxy,
      "/healthz": apiProxy,
      "/bootstrap": apiProxy,
    },
  },
  preview: {
    host: "127.0.0.1",
    proxy: {
      "/api": apiProxy,
      "/healthz": apiProxy,
      "/bootstrap": apiProxy,
    },
  },
  build: { target: "es2022", sourcemap: false },
});
