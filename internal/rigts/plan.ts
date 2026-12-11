
/** The fields of a plan call. Generated from internal/config. */
interface PlanFields {
  readonly id: string;
  readonly kind: "link" | "file" | "step" | "clean" | "skills";
  readonly at: string;
  readonly via?: readonly string[];
  readonly call: string;
  readonly target?: string;
  readonly source?: string;
  readonly sync?: boolean;
  readonly format?: "json" | "toml" | "ini" | "gitconfig" | "text";
  readonly name?: string;
  readonly folders?: readonly string[];
  readonly env?: readonly string[];
  readonly when?: readonly string[];
}

/** The result of aqt-rig plan --json. */
export interface ProfilePlan {
  readonly profile: string;
  readonly os: "linux" | "mac" | "windows";
  readonly calls: readonly PlannedCall[];
}

/** The result of aqt-rig plan --from with --json. */
export interface PlanComparison {
  readonly profile: string;
  readonly os: "linux" | "mac" | "windows";
  readonly from: string;
  readonly from_os: "linux" | "mac" | "windows";
  readonly changes: readonly {
    readonly change: "added" | "changed" | "removed" | "moved";
    readonly call: string;
    readonly was?: string;
    readonly after?: string;
    readonly was_after?: string;
  }[];
}
