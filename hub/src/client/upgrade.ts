import type { Offer } from "../contract/index.ts";
import type { Runner } from "../contract/index.ts";

export const standardPhases = ["rig", "sync", "tools"] as const;
export type StandardPhase = (typeof standardPhases)[number];

export type UpgradeTask = {
  phase: string;
  task: string;
};

export type PlannedJob = {
  phase: string;
  project: string;
  task: string;
  worker: string;
  commit: string;
};

type Options = {
  project: string;
  tasks: ReadonlyArray<UpgradeTask>;
  pins: ReadonlyArray<string>;
};

/** Selects one current offer per requested task and worker without submitting anything. */
export function planUpgrade(runners: ReadonlyArray<Runner>, options: Options): Array<PlannedJob> {
  const pins = new Set(options.pins);
  const planned: Array<PlannedJob> = [];
  for (const { phase, task } of options.tasks) {
    const candidates = runners.flatMap((runner) => {
      if (runner.blocked !== null || (pins.size > 0 && !pins.has(runner.worker))) {
        return [];
      }
      const offer = runner.offers.find((entry) => entry.project === options.project && entry.task === task);
      return offer === undefined ? [] : [{ runner, offer }];
    });
    if (pins.size > 0) {
      const missing = [...pins].filter((worker) => !candidates.some(({ runner }) => runner.worker === worker));
      if (missing.length > 0) {
        throw new Error(`${phase} needs ${options.project}/${task} on ${missing.join(", ")}`);
      }
    }
    if (candidates.length === 0) {
      throw new Error(`no ready worker offers ${options.project}/${task}`);
    }
    for (const { runner, offer } of candidates) {
      planned.push(job(phase, options.project, task, runner.worker, offer));
    }
  }
  return planned;
}

function job(phase: string, project: string, task: string, worker: string, offer: Offer): PlannedJob {
  return { phase, project, task, worker, commit: offer.head };
}
