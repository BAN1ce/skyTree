import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

const brokerTarget = process.env.VITE_BROKER_URL ?? "http://localhost:9526";

export default defineConfig({
  base: "/console/",
  plugins: [react(), tailwindcss()],
  server: {
    port: 5175,
    proxy: {
      "/api": { target: brokerTarget, changeOrigin: true },
      "/metrics": { target: brokerTarget, changeOrigin: true },
      "/health": { target: brokerTarget, changeOrigin: true },
    },
  },
});
