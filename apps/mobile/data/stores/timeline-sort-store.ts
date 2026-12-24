/**
 * Mobile preference store for issue timeline thread ordering.
 *
 * Mirrors web's `useTimelineSortStore`: defaults to `"latest_reply"` so the
 * most recently replied-to thread appears at the bottom near the composer,
 * with `"created"` preserving strict root-comment chronological order.
 */
import { create } from "zustand";
import type { TimelineThreadSort } from "@multica/core/issues/timeline-sort";

interface TimelineSortState {
  sort: TimelineThreadSort;
  setSort: (sort: TimelineThreadSort) => void;
  toggleSort: () => void;
}

export const useTimelineSortStore = create<TimelineSortState>((set) => ({
  sort: "latest_reply",
  setSort: (sort) => set({ sort }),
  toggleSort: () =>
    set((state) => ({
      sort: state.sort === "latest_reply" ? "created" : "latest_reply",
    })),
}));
