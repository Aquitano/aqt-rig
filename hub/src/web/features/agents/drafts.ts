import { create } from "zustand";

export type Draft = { base: string; original: string; text: string };
type Drafts = Record<string, Draft>;

// Unsaved edits stay in memory while the tab moves between views. They are never written to storage.
export const useDrafts = create<{ drafts: Drafts; setDrafts: (change: (drafts: Drafts) => Drafts) => void }>((set) => ({
  drafts: {},
  setDrafts: (change) => set(({ drafts }) => ({ drafts: change(drafts) })),
}));

export const unsaved = (drafts: Drafts) => Object.values(drafts).some((draft) => draft.original !== draft.text);
