/**
 * Mobile preference store for issue timeline thread ordering.
 *
 * Mirrors web's `useTimelineSortStore`: defaults to `"latest_reply"` so the
 * most recently replied-to thread appears at the bottom near the composer,
 * with `"created"` preserving strict root-comment chronological order.
 * Persisted via `expo-secure-store` (matching `lib/use-color-scheme.ts`).
 */
import * as SecureStore from "expo-secure-store";
import { create } from "zustand";
import type { TimelineThreadSort } from "@multica/core/issues/timeline-sort";

const STORAGE_KEY = "multica_timeline_sort";

let userModified = false;
let hydrateStarted = false;

interface TimelineSortState {
  sort: TimelineThreadSort;
  setSort: (sort: TimelineThreadSort) => void;
  toggleSort: () => void;
  hydrate: () => void;
}

export const useTimelineSortStore = create<TimelineSortState>((set) => ({
  sort: "latest_reply",
  setSort: (sort) => {
    userModified = true;
    set({ sort });
    void SecureStore.setItemAsync(STORAGE_KEY, sort).catch(() => {});
  },
  toggleSort: () => {
    userModified = true;
    set((state) => {
      const next: TimelineThreadSort =
        state.sort === "latest_reply" ? "created" : "latest_reply";
      void SecureStore.setItemAsync(STORAGE_KEY, next).catch(() => {});
      return { sort: next };
    });
  },
  hydrate: () => {
    if (hydrateStarted) return;
    hydrateStarted = true;
    void SecureStore.getItemAsync(STORAGE_KEY)
      .then((saved) => {
        if (userModified) return;
        if (saved === "latest_reply" || saved === "created") {
          set({ sort: saved });
        }
      })
      .catch(() => {
        // Read failures are non-fatal; keep default `"latest_reply"`.
      });
  },
}));
