import type { SetStateAction } from "react";
import { create } from "zustand";
import type { Drafts } from "../features/agents/agents";

// Unsaved edits stay in memory while the tab moves between views. They are never written to storage.
export const useDrafts = create<{ drafts: Drafts; setDrafts: (next: SetStateAction<Drafts>) => void }>((set) => ({
  drafts: {},
  setDrafts: (next) => set((state) => ({ drafts: typeof next === "function" ? next(state.drafts) : next })),
}));

export const unsaved = (drafts: Drafts) => Object.values(drafts).some((draft) => draft.original !== draft.text);
