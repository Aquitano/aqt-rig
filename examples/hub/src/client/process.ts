import { execFile, type ChildProcess } from "node:child_process";

export const windows = process.platform === "win32";

/** Spawn options that let `signalTree` reach everything the child starts. */
export const ownTree = { detached: !windows, windowsHide: true } as const;

/**
 * Signals `child` and what it started. On POSIX that is its process group, which outlives the child
 * itself, so `child` must have been spawned with `ownTree`. Windows finds the others through the
 * child, so the child must still be running, and it can only end them at once, whatever `signal` says.
 */
export function signalTree(child: ChildProcess, signal: "SIGTERM" | "SIGKILL") {
  const { pid } = child;
  if (pid === undefined) {
    return;
  }
  if (windows) {
    execFile("taskkill", ["/PID", String(pid), "/T", "/F"], { windowsHide: true }, () => {});
  } else {
    try {
      process.kill(-pid, signal);
    } catch {
      child.kill(signal);
    }
  }
}
