
/** What aqt-rig status --json prints. */
export interface Status {
  readonly schema_version: number;
  readonly machine: {
    readonly name: string;
    readonly id: string;
    readonly profile: string;
    readonly profile_source: "assigned" | "remembered" | "default" | "";
    readonly os: "linux" | "mac" | "windows";
    readonly aqt_rig_version: string;
    readonly aqt_rig_pin: string;
    readonly aqt_rig_pin_verdict: "unpinned" | "matches" | "mismatch" | "satisfied" | "too-old" | "dev";
  };
  readonly repo: {
    readonly path: string;
    readonly branch: string;
    readonly upstream: string;
    readonly local_only: boolean;
    readonly head: string;
    readonly unpushed: number;
    readonly behind: number;
    readonly unpushed_own_skills_only: boolean;
    readonly error?: string;
  };
  /** The whole machine, where it follows the hosts of rig.ts. */
  readonly host?: {
    readonly schema_version: 1;
    readonly machine: string;
    readonly commit: string;
    readonly subject: string;
    readonly checked_at: string;
    readonly problems: readonly { readonly code: string; readonly message: string }[];
    readonly waiting: readonly { readonly module: string; readonly changes: readonly string[] }[];
    readonly failed: readonly { readonly module: string; readonly why: string }[];
    /** The command that applies what waits, or nothing. */
    readonly remedy: string;
  };
  readonly rollback?:
    | {
        readonly target: string;
        readonly profile: string;
        readonly branch: string;
      }
    | {
        readonly error: string;
      };
  readonly sync: {
    readonly state: "ok" | "offline" | "conflict" | "blocked" | "push-failed" | "error" | "never";
    readonly last_attempt_at: string | null;
    readonly last_ok_at: string | null;
    readonly first_attempt_at: string | null;
    readonly push_failing_since: string | null;
    readonly held_since: string | null;
    readonly interval_seconds: number;
    readonly reason: {
      readonly code: "not-on-branch" | "detached-head" | "no-upstream" | "operation-in-progress" | "fetch-failed" | "conflict" | "update-refused" | "rig-version" | "push-failed" | "unfinished" | "config-invalid" | "profile-unknown" | "unexpected";
      readonly message: string;
      readonly files?: readonly string[];
    } | null;
    readonly committed: readonly {
      readonly skill?: string;
      readonly file?: string;
      readonly hash: string;
    }[] | null;
    readonly pushed: number;
    readonly held: number;
    readonly shared_settings?: readonly {
      readonly file: string;
      readonly key: string;
      readonly state: "shared" | "conflict" | "held";
      readonly reason?: "config-unpushed" | "no-push" | "push-failed" | "not-allowed" | "no-commit" | "sign-failed" | "sign-by-hand";
    }[];
    readonly hint?: string;
  };
  readonly waiting: {
    readonly copied_skills: number;
    readonly own_skills_quiet: number;
    readonly own_skills_staged: number;
    readonly own_skills_nested_repo: number;
    readonly outside_skills: number;
    readonly marked_files_quiet: number;
    readonly marked_files_staged: number;
    readonly marked_files_nested_repo: number;
    readonly own_skills_ready: readonly string[] | null;
    readonly files: readonly {
      readonly path: string;
      readonly why: "copied-skill" | "quiet" | "staged" | "outside-skills" | "nested-repo";
    }[] | null;
    readonly hint?: string;
    readonly error?: string;
  };
  readonly apply: {
    readonly state: "ok" | "failed" | "held-back" | "error" | "never";
    readonly started_at: string | null;
    readonly at: string | null;
    readonly unattended: boolean;
    readonly head: string;
    readonly failed: readonly string[] | null;
    readonly held_back: readonly string[] | null;
    readonly held_back_since: string | null;
    readonly in_the_way: readonly string[] | null;
    readonly undo_waiting: readonly string[] | null;
    readonly error?: string;
    readonly changes: {
      readonly steps?: readonly {
        readonly name: string;
        readonly outcome: "installed" | "failed" | "undone";
        readonly duration_ms: number;
      }[];
      readonly links?: readonly {
        readonly action: "made" | "removed";
        readonly path: string;
        readonly source?: string;
        readonly moved_to?: string;
      }[];
      readonly skills?: readonly {
        readonly action: "linked" | "unlinked";
        readonly agent?: string;
        readonly skill: string;
        readonly path: string;
        readonly moved_to?: string;
      }[];
      readonly files?: readonly {
        readonly action: "created" | "updated" | "merged" | "overwritten" | "link-replaced" | "gave-back" | "removed" | "set-aside";
        readonly name: string;
        readonly path: string;
        readonly moved_to?: string;
      }[];
    };
  };
  readonly files: {
    readonly differ: readonly {
      readonly name: string;
      readonly path: string;
      readonly difference: "differs" | "not-generated" | "waits-for-values" | "cannot-render" | "unreadable" | "in-the-way";
    }[] | null;
    readonly error?: string;
  };
  readonly skills: {
    readonly agents: readonly {
      readonly name: string;
      readonly dir: string;
      readonly linked: number;
      readonly not_linked: readonly {
        readonly skill: string;
        readonly why: "command-missing" | "in-the-way" | "not-linked-yet";
        readonly command?: string;
      }[] | null;
      readonly blocked: boolean;
    }[] | null;
    readonly error?: string;
  };
  readonly upgrade: {
    readonly state: "ok" | "failed" | "never";
    readonly at: string | null;
    readonly failed: readonly string[] | null;
    readonly managers: readonly {
      readonly manager: string;
      readonly outcome: "ran" | "skipped" | "failed";
      readonly message?: string;
      readonly changed?: readonly {
        readonly tool: string;
        readonly from: string;
        readonly to: string;
      }[];
    }[] | null;
    readonly error?: string;
  };
  readonly self_upgrade?: {
    readonly release: string;
    readonly at: string;
    readonly error: string;
  };
  readonly timer: {
    readonly state: "on" | "outdated" | "off" | "unknown";
    readonly linger?: boolean;
    readonly error?: string;
  };
  readonly report: {
    readonly at: string | null;
    readonly error: string;
  };
  readonly extensions: {
    readonly commit: string;
    readonly failed: readonly {
      readonly name: string;
      readonly event: "sync" | "apply" | "upgrade" | "init";
      readonly error: string;
      readonly at: string;
    }[] | null;
    readonly off: boolean;
  };
  readonly logs: {
    readonly sync: string;
  };
  readonly health: {
    readonly verdict: "ok" | "attention" | "failing";
    readonly findings: readonly {
      readonly severity: "attention" | "failing";
      readonly code: "sync-stopped" | "rig-version-held" | "apply-failed" | "repo-unreadable" | "skills-unreadable" | "file-failing" | "push-failing" | "push-held" | "apply-held" | "sync-overdue" | "in-the-way" | "undo-waiting" | "waiting-for-values" | "files-unchecked" | "timer-off" | "timer-outdated" | "timer-unknown" | "linger-off" | "extension-failed" | "upgrade-failed" | "report-failed";
      readonly message: string;
    }[] | null;
  };
}
