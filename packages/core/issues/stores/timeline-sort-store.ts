import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../../platform/storage";
import type { TimelineThreadSort } from "../timeline-sort";

/**
 * Personal preference for ordering top-level threads in the issue timeline.
 *
 * `latest_reply` (default) places the most recently replied-to thread at the
 * bottom, closest to the composer and "Jump to latest". `created` preserves
 * strict root-comment chronological order. Persists globally via
 * `defaultStorage` as a personal reading habit (like composer stickiness).
 */
interface TimelineSortStore {
  sort: TimelineThreadSort;
  setSort: (sort: TimelineThreadSort) => void;
}

export const useTimelineSortStore = create<TimelineSortStore>()(
  persist(
    (set) => ({
      sort: "latest_reply",
      setSort: (sort) => set({ sort }),
    }),
    {
      name: "multica_timeline_sort",
      storage: createJSONStorage(() => defaultStorage),
    },
  ),
);
