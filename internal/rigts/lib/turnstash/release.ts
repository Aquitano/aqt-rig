type Platform = `${"linux" | "darwin" | "windows"}-${"x64" | "arm64"}`;

/** The TurnStash release to install, with the digests from its SHA256SUMS. Undefined until a release has executables. */
export const release: { readonly version: string; readonly sha256: Readonly<Record<Platform, string>> } | undefined = undefined;
