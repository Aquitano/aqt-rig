import { useMemo, useState, type Dispatch, type SetStateAction } from "react";
import { useMutation } from "@tanstack/react-query";
import { ArrowUpRight, Check, Download, GitPullRequest, PenLine } from "lucide-react";
import { createTwoFilesPatch } from "diff";
import type { Catalog, Change } from "../../../contract";
import { group, type Category } from "../../../domain/inventory";
import { live, message, requests } from "../../hub";
import { download, Modal } from "../../ui";
import { useFile } from "./catalog";

type Draft = { base: string; original: string; text: string };
export type Drafts = Record<string, Draft>;
export type DraftProps = { drafts: Drafts; setDrafts: Dispatch<SetStateAction<Drafts>> };

const largest = 262_144;

function Diff({ patch }: { patch: string }) {
  return (
    <pre className="diff" aria-label="Git diff" tabIndex={0}>
      {patch.split("\n").map((line, i) => (
        <span
          key={i}
          className={
            line.startsWith("+") ? "added" : line.startsWith("-") ? "removed" : line.startsWith("@@") ? "blue" : ""
          }
        >
          {line}
          {"\n"}
        </span>
      ))}
    </pre>
  );
}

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
  const [result, setResult] = useState<Change>();
  const stored = drafts[path];
  const file = useFile(catalog.base, path, !stored && !result);
  const draft: Draft | undefined =
    stored ?? (file.data && { base: catalog.base, original: file.data.text, text: file.data.text });
  const original = draft?.original ?? "";
  const text = draft?.text ?? "";
  const changed = original !== text;
  const outdated = !!draft && draft.base !== catalog.base;
  const drop = (target: string) =>
    setDrafts((list) => {
      const { [target]: _, ...rest } = list;
      return rest;
    });
  const propose = useMutation({
    mutationFn: requests.proposeEdit,
    onSuccess: (change, edit) => {
      setResult(change);
      setReview(false);
      drop(edit.path);
      refresh();
    },
  });
  const saving = propose.isPending;
  const error = propose.error ?? (stored ? null : file.error);
  const patch = useMemo(
    () =>
      review && changed ? createTwoFilesPatch("a/" + path, "b/" + path, original, text, "", "", { context: 3 }) : "",
    [review, changed, path, original, text],
  );
  function reload() {
    refresh();
    propose.reset();
    if (file.isError) {
      void file.refetch();
    }
  }
  function discard() {
    if (error || outdated) {
      reload();
    }
    drop(path);
    setReview(false);
  }
  return (
    <Modal
      title={result ? "Pull request created" : review ? "Review Git diff" : category}
      wide
      close={() => {
        if (!saving) {
          close();
        }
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
            <button type="button" className="action" onClick={close}>
              View rollout
            </button>
          </div>
        </>
      ) : (
        <>
          <div className="editor-baseline tw:flex tw:flex-wrap tw:items-center tw:gap-2.5 tw:pb-4 tw:text-[13px] tw:text-muted">
            <strong>{catalog.repo}</strong>
            <code>{(draft?.base ?? catalog.base).slice(0, 10)}</code>
            <span className="tw:ml-auto tw:max-[760px]:ml-0">{live ? "Review branch" : "Sample · Local only"}</span>
          </div>
          {!review && paths.length > 1 ? (
            <label className="field">
              File
              <select
                value={path}
                onChange={(e) => {
                  propose.reset();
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
          {!draft && !error && <p role="status">Loading file…</p>}
          {draft && !review && (
            <textarea
              aria-label="File contents"
              spellCheck={false}
              value={draft.text}
              onChange={(e) => {
                const value = e.currentTarget.value;
                const typed = original.includes("\r\n") ? value.replaceAll("\n", "\r\n") : value;
                setDrafts((list) => ({ ...list, [path]: { ...draft, text: typed } }));
              }}
            />
          )}
          {patch && <Diff patch={patch} />}
          {outdated && (
            <p role="alert">
              The baseline changed. Download your diff before discarding this draft and loading the new version.
            </p>
          )}
          {error && (
            <p role="alert">
              {message(error)}{" "}
              <button type="button" className="blue" onClick={reload}>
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
                <button type="button" className="action" disabled={saving} onClick={() => setReview(false)}>
                  <PenLine size={15} />
                  Edit
                </button>
                <button
                  type="button"
                  className={live ? "action" : "action primary"}
                  disabled={!patch}
                  onClick={() => download(path.replaceAll("/", "-") + ".patch", patch)}
                >
                  <Download size={15} />
                  Download patch
                </button>
                {live && (
                  <button
                    type="button"
                    className="action primary"
                    disabled={!patch || saving || outdated}
                    onClick={() => {
                      if (draft && changed && !outdated && !saving) {
                        propose.mutate({ base: draft.base, path, text });
                      }
                    }}
                  >
                    <GitPullRequest size={16} />
                    {saving ? "Creating…" : "Approve and open PR"}
                  </button>
                )}
              </>
            ) : (
              <>
                {(changed || outdated || error) && (
                  <button type="button" className="action" onClick={discard}>
                    {changed ? "Discard changes" : "Reload file"}
                  </button>
                )}
                <button
                  type="button"
                  className="action primary"
                  disabled={!changed || !text.trim() || text.length > largest}
                  onClick={() => {
                    propose.reset();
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
