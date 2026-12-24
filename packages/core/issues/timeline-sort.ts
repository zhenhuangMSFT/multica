import type { TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "./comment-deletion";

export type TimelineThreadSort = "latest_reply" | "created";

export interface TimelineSortSlot {
  created_at: string;
  id: string;
}

/**
 * Stable-ascending sort for flat TimelineEntry[] caches.
 *
 * All writers that append to an issue timeline cache MUST pass through
 * this helper so the display order stays `created_at` ASC (id tie-breaker)
 * even when WebSocket events and mutation onSuccess callbacks arrive
 * out of chronological order.
 *
 * Observers that mutate in place (map / filter by id) don't need this —
 * they preserve the existing relative order.
 */
export function sortTimelineEntriesAsc(entries: TimelineEntry[]): TimelineEntry[] {
  entries.sort((a, b) => {
    if (a.created_at !== b.created_at) {
      return a.created_at < b.created_at ? -1 : 1;
    }
    return a.id < b.id ? -1 : 1;
  });
  return entries;
}

/**
 * Sort slot for a top-level comment thread in "latest reply at bottom" mode:
 * the greatest `(created_at, id)` across the root comment and its non-deleted
 * replies. Edits (`updated_at`), reactions, and thread resolution (`resolved_at`)
 * deliberately do not bump the thread.
 */
export function threadLatestActivityAt(
  root: TimelineEntry,
  replies: readonly TimelineEntry[],
): TimelineSortSlot {
  let best: TimelineSortSlot = { created_at: root.created_at, id: root.id };
  for (const reply of replies) {
    if (isDeletedComment(reply)) continue;
    if (
      reply.created_at > best.created_at ||
      (reply.created_at === best.created_at && reply.id > best.id)
    ) {
      best = { created_at: reply.created_at, id: reply.id };
    }
  }
  return best;
}
