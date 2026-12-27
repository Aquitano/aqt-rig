import nkzw from "@nkzw/oxlint-config";
import { defineConfig } from "oxlint";

export default defineConfig({
  extends: [nkzw],
  env: nkzw.env,
  overrides: [
    {
      // Rig checks this generated contract byte for byte against its CLI contract.
      files: ["src/contract/status.ts"],
      rules: { "typescript/array-type": "off" },
    },
  ],
});
