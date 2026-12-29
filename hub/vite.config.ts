import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { viteSingleFile } from "vite-plugin-singlefile";

export default defineConfig({
  plugins: [tailwindcss(), react(), viteSingleFile()],
  // dist also holds the Node bundles and files built elsewhere, so Vite only replaces index.html.
  // The dashboard is one file, with no modules to preload.
  build: { emptyOutDir: false, modulePreload: false },
});
