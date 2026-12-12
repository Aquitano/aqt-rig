import { createHash } from "node:crypto";
import { readFile, readdir, statfs } from "node:fs/promises";
import { arch, cpus, homedir, platform, release, totalmem } from "node:os";
import { join } from "node:path";
import si from "systeminformation";
import { Schema } from "effect";
import { inventory, sample, type Inventory, type Sample } from "../contract/index.ts";
import type { WorkerConfig } from "./config.ts";

const gib = 2 ** 30;
const kib = (bytes?: number | null) => (bytes != null && bytes >= 0 ? bytes / 1024 : null);
const decodeSample = Schema.decodeUnknownSync(sample);
const decodeInventory = Schema.decodeUnknownSync(inventory);
const available = (n?: number | null) => (n != null && n >= 0 ? n : null);

export async function collect(config: WorkerConfig): Promise<Sample> {
  const volume = config.volume ?? homedir();
  const [disk, load, ram, network, io, battery, cpu, graphics] = await Promise.all([
    statfs(volume),
    si.currentLoad().catch(() => null),
    si.mem(),
    si.networkStats().catch(() => []),
    si.fsStats().catch(() => null),
    si.battery().catch(() => null),
    si.cpuTemperature().catch(() => null),
    si.graphics().catch(() => null),
  ]);
  const gpu = graphics?.controllers.find(
    (c) => c.utilizationGpu !== undefined || c.temperatureGpu !== undefined || c.fanSpeed !== undefined,
  );
  const onBattery = battery?.hasBattery ? !battery.acConnected && !battery.isCharging : battery ? false : null;
  const os = platform();
  return decodeSample({
    os: os === "darwin" ? "mac" : os === "win32" ? "windows" : os,
    arch: arch(),
    system: `${os} ${release()}`,
    chip: cpus()[0]?.model ?? arch(),
    cores: cpus().length || 1,
    cpu: available(load?.currentLoad),
    memory: totalmem() / gib,
    ram: (ram.active / ram.total) * 100,
    gpu: available(gpu?.utilizationGpu),
    gpuFan: available(gpu?.fanSpeed),
    cpuTemp: available(cpu?.main),
    gpuTemp: available(gpu?.temperatureGpu),
    battery: onBattery,
    power: battery?.hasBattery ? `${onBattery ? "Battery" : "AC"} · ${battery.percent}%` : null,
    received: kib(network[0]?.rx_sec),
    sent: kib(network[0]?.tx_sec),
    read: kib(io?.rx_sec),
    write: kib(io?.wx_sec),
    volume: config.volume ?? "Home",
    free: (disk.bavail * disk.bsize) / gib,
    total: (disk.blocks * disk.bsize) / gib,
  });
}

export async function fileHash(path: string) {
  try {
    const bytes = await readFile(path);
    return createHash("sha1").update(`blob ${bytes.length}\0`).update(bytes).digest("hex");
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      return null;
    }
    throw error;
  }
}

export async function observe(agents: WorkerConfig["agents"]): Promise<Inventory> {
  const result = [];
  for (const [agent, config] of Object.entries(agents)) {
    const folder = config.skills;
    const entries = await readdir(folder, { withFileTypes: true }).catch((error: NodeJS.ErrnoException) => {
      if (error.code === "ENOENT") {
        return [];
      }
      throw error;
    });
    const skills = [];
    for (const entry of entries) {
      if (!entry.isDirectory() && !entry.isSymbolicLink()) {
        continue;
      }
      const hash = await fileHash(join(folder, entry.name, "SKILL.md"));
      if (hash) {
        skills.push({ name: entry.name, hash });
      }
    }
    result.push({ agent, instructions: await fileHash(config.instructions), skills });
  }
  return decodeInventory(result);
}
