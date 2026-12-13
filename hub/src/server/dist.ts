// Run from source, this module sits in src/server. Bundled, it sits in dist beside the files it reads.
const here = new URL(".", import.meta.url);
export const dist = here.pathname.endsWith("/dist/") ? here : new URL("../../dist/", here);
