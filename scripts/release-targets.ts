export const runners = [
  ["ubuntu-24.04", "x86_64-unknown-linux-musl", "linux_amd64"],
  ["ubuntu-24.04-arm", "aarch64-unknown-linux-musl", "linux_arm64"],
  ["macos-15-intel", "x86_64-apple-darwin", "darwin_amd64"],
  ["macos-15", "aarch64-apple-darwin", "darwin_arm64"],
  ["windows-2025", "x86_64-pc-windows-msvc", "windows_amd64"],
  ["windows-11-arm", "aarch64-pc-windows-msvc", "windows_arm64"],
].map(([runner, target, platform]) => {
  const key = platform.replace("darwin", "mac");
  const extension = platform.startsWith("windows") ? ".exe" : "";
  return { runner, target, platform, key, extension, worker: `argus-worker-${key}${extension}` };
});
