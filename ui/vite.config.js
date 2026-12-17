import { defineConfig } from "vite";

export default defineConfig({
  base: "./",
  server: { host: "127.0.0.1", port: 5173, open: false },
  build: {
    target: "es2020",
    rollupOptions: {
      input: {
        main: "index.html",
        console: "console.html",
      },
    },
  },
});
