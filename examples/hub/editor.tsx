import { useEffect, useMemo, useState, type Dispatch, type SetStateAction } from "react";
import { ArrowUpRight, Check, Download, GitPullRequest, PenLine } from "lucide-react";
import { createTwoFilesPatch } from "diff";
import { api, live, message } from "./hub";
import { baseline } from "./fleet";
import type { Catalog, Change } from "./server/github";
import { group, instructions, skillFolder, type Category } from "./inventory";
import { download, Modal } from "./ui";
import guidance from "../config-repo/common/agents/AGENTS.md?raw";
import review from "../config-repo/common/agents/skills/review/SKILL.md?raw";
import pdfTools from "../config-repo/common/agents/skills/pdf-tools/SKILL.md?raw";
import configs from "../config-repo/modules/agents.ts?raw";
import fleet from "./rig/modules/fleet.ts?raw";
import forge from "./rig/modules/forge.ts?raw";
import gateway from "./rig/modules/gateway.ts?raw";
import turnstash from "./rig/modules/turnstash.ts?raw";

const examples: Record<string, string> = {
  [instructions]: guidance,
  [skillFolder + "review/SKILL.md"]: review,
  [skillFolder + "pdf-tools/SKILL.md"]: pdfTools,
  "modules/agents.ts": configs,
  "modules/fleet.ts": fleet,
  "modules/forge.ts": forge,
  "modules/gateway.ts": gateway,
  "modules/turnstash.ts": turnstash,
};
export const sampleCatalog: Catalog = {
  base: baseline,
  repo: "Sample config",
  files: Object.keys(examples).map((path) => ({ path, sha: baseline })),
  changes: [
    {
      path: instructions,
      number: 42,
      branch: "rig/agents-42",
      state: "merged",
      merge: baseline,
      url: "",
      applied: ["Atlas", "Haven", "Selene", "Ember"],
      checkedOut: ["Juniper"],
      unknown: [],
    },
  ],
};

type Draft = { base: string; original: string; text: string };
export type Drafts = Record<string, Draft>;
export type DraftProps = { drafts: Drafts; setDrafts: Dispatch<SetStateAction<Drafts>> };

export function Editor({
  catalog,
  category,
  drafts,
  setDrafts,
  close,
  refresh,
}: DraftProps & {
  catalog: Catalog;
  category: Category;
  close: () => void;
  refresh: () => void;
}) {
  const paths = catalog.files.filter((f) => group(f.path) === category).map((f) => f.path);
  const [path, pick] = useState(paths[0]);
  const [review, setReview] = useState(false);
  const [saving, setSaving] = useState(false);
  const [result, setResult] = useState<Change>();
  const [error, setError] = useState("");
  const [attempt, retry] = useState(0);
  const draft = drafts[path];
  const base = catalog.base;
  const changed = draft && draft.original !== draft.text;
  const outdated = draft && draft.base !== base;
  useEffect(() => {
    if (draft || result || !path) return;
    let stopped = false;
    const load = live
      ? api<{ text: string }>(`config/file?${new URLSearchParams({ path, base })}`)
      : Promise.resolve({ text: examples[path] });
    load
      .then(({ text }) => {
        if (!stopped) setDrafts((list) => ({ ...list, [path]: { base, text, original: text } }));
      })
      .catch((e) => {
        if (!stopped) setError(message(e));
      });
    return () => {
      stopped = true;
    };
  }, [path, base, draft, result, setDrafts, attempt]);
  const patch = useMemo(
    () =>
      review && changed
        ? createTwoFilesPatch("a/" + path, "b/" + path, draft.original, draft.text, "", "", { context: 3 })
        : "",
    [review, changed, path, draft],
  );
  function discard() {
    if (error || outdated) refresh();
    retry((n) => n + 1);
    setDrafts((previous) => {
      const current = { ...previous };
      delete current[path];
      return current;
    });
    setReview(false);
    setError("");
  }
  async function propose() {
    setSaving(true);
    setError("");
    try {
      const pr = await api<Change>("config/pr", { base: draft.base, path, text: draft.text });
      setResult(pr);
      discard();
      refresh();
    } catch (e) {
      setError(message(e));
    } finally {
      setSaving(false);
    }
  }
  return (
    <Modal
      title={result ? "Pull request created" : review ? "Review Git diff" : category}
      wide
      close={() => {
        if (!saving) close();
      }}
    >
      {result ? (
        <>
          <p>
            {result.branch} · {result.path}
          </p>
          <a className="blue inline" href={result.url} target="_blank" rel="noreferrer">
            Open pull request #{result.number} <ArrowUpRight size={16} />
          </a>
          <div className="actions">
            <button className="action" onClick={close}>
              View rollout
            </button>
          </div>
        </>
      ) : (
        <>
          <div className="editor-baseline">
            <strong>{catalog.repo}</strong>
            <code>{(draft?.base ?? base).slice(0, 10)}</code>
            <span>{live ? "Review branch" : "Sample · Local only"}</span>
          </div>
          {!review && paths.length > 1 ? (
            <label className="field">
              File
              <select
                value={path}
                onChange={(e) => {
                  setError("");
                  pick(e.target.value);
                }}
              >
                {paths.map((p) => (
                  <option key={p}>{p}</option>
                ))}
              </select>
            </label>
          ) : (
            <p>
              <code>{path}</code>
            </p>
          )}
          {!draft && !error && <p>Loading file…</p>}
          {draft && !review && (
            <textarea
              aria-label="File contents"
              spellCheck={false}
              value={draft.text}
              onChange={(e) => {
                const value = e.currentTarget.value;
                const text = draft.original.includes("\r\n") ? value.replaceAll("\n", "\r\n") : value;
                setDrafts((list) => ({ ...list, [path]: { ...draft, text } }));
              }}
            />
          )}
          {patch && (
            <pre className="diff" aria-label="Git diff">
              {patch.split("\n").map((line, i) => (
                <span
                  key={i}
                  className={
                    line.startsWith("+")
                      ? "added"
                      : line.startsWith("-")
                        ? "removed"
                        : line.startsWith("@@")
                          ? "blue"
                          : ""
                  }
                >
                  {line}
                  {"\n"}
                </span>
              ))}
            </pre>
          )}
          {outdated && (
            <p role="alert">
              The baseline changed. Download your diff before discarding this draft and loading the new version.
            </p>
          )}
          {error && (
            <p role="alert">
              {error}{" "}
              <button
                type="button"
                className="blue"
                onClick={() => {
                  setError("");
                  refresh();
                  retry((n) => n + 1);
                }}
              >
                Refresh baseline
              </button>
            </p>
          )}
          {review && (
            <p>
              {live
                ? "This creates one review branch and pull request. Machines can pick up the file after the merge."
                : "You can apply this patch to the example config repo. Sample edits stay in this tab."}
            </p>
          )}
          <div className="actions">
            {review ? (
              <>
                <button className="action" disabled={saving} onClick={() => setReview(false)}>
                  <PenLine size={15} />
                  Edit
                </button>
                <button
                  className={live ? "action" : "action primary"}
                  onClick={() => download(path.replaceAll("/", "-") + ".patch", patch)}
                >
                  <Download size={15} />
                  Download patch
                </button>
                {live && (
                  <button className="action primary" disabled={!patch || saving || outdated} onClick={propose}>
                    <GitPullRequest size={16} />
                    {saving ? "Creating…" : "Approve and open PR"}
                  </button>
                )}
              </>
            ) : (
              <>
                {(changed || outdated || error) && (
                  <button className="action" onClick={discard}>
                    {changed ? "Discard changes" : "Reload file"}
                  </button>
                )}
                <button
                  className="action primary"
                  disabled={!changed || !draft.text.trim() || draft.text.length > 262144}
                  onClick={() => {
                    setError("");
                    setReview(true);
                  }}
                >
                  <Check size={16} />
                  Review diff
                </button>
              </>
            )}
          </div>
        </>
      )}
    </Modal>
  );
}
