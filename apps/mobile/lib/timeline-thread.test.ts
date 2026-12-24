// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { coalesceTimelineRows } from "./timeline-coalesce";
import {
  buildTimelineRows,
  collectSettledTimelineEntryIds,
  findTimelineJumpTargetIndex,
  findTimelineRowIndexByCommentId,
  reconcileUnreadTimelineIds,
} from "./timeline-thread";

function comment(
  id: string,
  createdAt: string,
  parentId: string | null = null,
  overrides: Partial<TimelineEntry> = {},
): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "user-1",
    content: id,
    parent_id: parentId,
    created_at: createdAt,
    updated_at: createdAt,
    comment_type: "comment",
    ...overrides,
  } as TimelineEntry;
}

function activity(
  id: string,
  createdAt: string,
  action = "status_changed",
): TimelineEntry {
  return {
    type: "activity",
    id,
    actor_type: "member",
    actor_id: "user-1",
    action,
    created_at: createdAt,
  } as TimelineEntry;
}

describe("buildTimelineRows", () => {
  it("moves the most recently replied-to thread to the bottom by default (latest_reply)", () => {
    const entries = [
      comment("root-1", "2026-06-11T10:00:00Z"),
      activity("act-1", "2026-06-11T10:30:00Z"),
      comment("root-2", "2026-06-11T11:00:00Z"),
      comment("reply-1", "2026-06-11T12:00:00Z", "root-1"),
    ];

    const rows = buildTimelineRows(entries);
    expect(rows.map((r) => r.entry.id)).toEqual(["act-1", "root-2", "root-1"]);
    expect(rows[2]!.replies.map((r) => r.id)).toEqual(["reply-1"]);
  });

  it("preserves root created_at order when sort is created", () => {
    const entries = [
      comment("root-1", "2026-06-11T10:00:00Z"),
      activity("act-1", "2026-06-11T10:30:00Z"),
      comment("root-2", "2026-06-11T11:00:00Z"),
      comment("reply-1", "2026-06-11T12:00:00Z", "root-1"),
    ];

    const rows = buildTimelineRows(entries, "created");
    expect(rows.map((r) => r.entry.id)).toEqual(["root-1", "act-1", "root-2"]);
  });

  it("does not bump a thread for a deleted reply", () => {
    const entries = [
      comment("root-1", "2026-06-11T10:00:00Z"),
      comment("root-2", "2026-06-11T11:00:00Z"),
      comment("reply-deleted", "2026-06-11T12:00:00Z", "root-1", {
        deleted_at: "2026-06-11T12:05:00Z",
      }),
    ];

    const rows = buildTimelineRows(entries, "latest_reply");
    expect(rows.map((r) => r.entry.id)).toEqual(["root-1", "root-2"]);
  });

  it("coalesces adjacent activities AFTER ordering bundled rows (matching web in both modes)", () => {
    const entries = [
      activity("act-1", "2026-06-11T10:00:00Z"),
      comment("root-1", "2026-06-11T10:00:30Z"),
      activity("act-2", "2026-06-11T10:01:00Z"),
      comment("reply-1", "2026-06-11T12:00:00Z", "root-1"),
    ];

    // In latest_reply mode, root-1 moves to the bottom so act-1 and act-2
    // become adjacent (within 2 minutes, same actor/action) and coalesce to ×2.
    const latestRows = coalesceTimelineRows(
      buildTimelineRows(entries, "latest_reply"),
    );
    expect(latestRows.map((r) => r.entry.id)).toEqual(["act-2", "root-1"]);
    expect(latestRows[0]!.entry.coalesced_count).toBe(2);

    // In created mode, root-1 stays between act-1 and act-2 so they remain
    // two separate rows.
    const createdRows = coalesceTimelineRows(
      buildTimelineRows(entries, "created"),
    );
    expect(createdRows.map((r) => r.entry.id)).toEqual([
      "act-1",
      "root-1",
      "act-2",
    ]);
    expect(createdRows[0]!.entry.coalesced_count).toBeUndefined();
    expect(createdRows[2]!.entry.coalesced_count).toBeUndefined();
  });

  it("orders nested and direct descendants chronologically inside a thread bundle", () => {
    const entries = [
      comment("root-1", "2026-06-11T10:00:00Z"),
      comment("reply-older", "2026-06-11T10:05:00Z", "root-1"),
      comment("reply-nested-older", "2026-06-11T10:10:00Z", "reply-older"),
      comment("reply-newest-direct", "2026-06-11T10:20:00Z", "root-1"),
    ];

    const rows = buildTimelineRows(entries, "latest_reply");
    // Chronological order puts the newest direct reply at the bottom of the
    // card (not ahead of the older nested reply as BFS would).
    expect(rows[0]!.replies.map((r) => r.id)).toEqual([
      "reply-older",
      "reply-nested-older",
      "reply-newest-direct",
    ]);
  });

  it("matches web coalescing exclusions (duplicate_added) and wakeup_checkin window", () => {
    const dupEntries = [
      activity("dup-1", "2026-06-11T10:00:00Z", "duplicate_added"),
      comment("root-1", "2026-06-11T10:00:30Z"),
      activity("dup-2", "2026-06-11T10:01:00Z", "duplicate_added"),
      comment("reply-1", "2026-06-11T12:00:00Z", "root-1"),
    ];
    const dupRows = coalesceTimelineRows(
      buildTimelineRows(dupEntries, "latest_reply"),
    );
    expect(dupRows.map((r) => r.entry.id)).toEqual([
      "dup-1",
      "dup-2",
      "root-1",
    ]);
    expect(dupRows[0]!.entry.coalesced_count).toBeUndefined();
    expect(dupRows[1]!.entry.coalesced_count).toBeUndefined();

    const checkinEntries = [
      activity("chk-1", "2026-06-11T10:00:00Z", "wakeup_checkin"),
      activity("chk-2", "2026-06-11T10:15:00Z", "wakeup_checkin"),
    ];
    const checkinRows = coalesceTimelineRows(
      buildTimelineRows(checkinEntries, "latest_reply"),
    );
    expect(checkinRows.map((r) => r.entry.id)).toEqual(["chk-2"]);
    expect(checkinRows[0]!.entry.coalesced_count).toBe(2);
  });

  it("tracks unread IDs from source entries, targets the containing row in both modes, and reconciles local echoes", () => {
    // 1. Empty initial load arms seenIds so the first remote arrival counts.
    const emptySeen = collectSettledTimelineEntryIds([]);
    const initialEntries = [
      comment("root-a", "2026-06-11T10:00:00Z"),
      comment("root-b", "2026-06-11T11:00:00Z"),
    ];
    const initialIds = collectSettledTimelineEntryIds(initialEntries);
    expect(reconcileUnreadTimelineIds([], initialIds, emptySeen)).toEqual([
      "root-a",
      "root-b",
    ]);

    // 2. Switching sort mode on unchanged source entries reports 0 new items
    //    (even when activity coalescing changes rendered row count).
    const statusFixture = [
      activity("act-1", "2026-06-11T10:00:00Z"),
      comment("root-1", "2026-06-11T10:00:30Z"),
      activity("act-2", "2026-06-11T10:01:00Z"),
      comment("reply-1", "2026-06-11T12:00:00Z", "root-1"),
    ];
    const statusSeen = collectSettledTimelineEntryIds(statusFixture);
    expect(
      reconcileUnreadTimelineIds([], collectSettledTimelineEntryIds(statusFixture), statusSeen),
    ).toEqual([]);

    // 3. Remote reply to root-a in [root-a, root-b] targets index 0 in created
    //    mode and index 1 in latest_reply mode; hidden reply tombstones are
    //    excluded.
    const withRemoteReply = [
      ...initialEntries,
      comment("reply-a1", "2026-06-11T12:00:00Z", "root-a"),
      comment("reply-tombstone", "2026-06-11T12:01:00Z", "root-a", {
        deleted_at: "2026-06-11T12:02:00Z",
      }),
    ];
    const nextIds = collectSettledTimelineEntryIds(withRemoteReply);
    expect(nextIds.has("reply-tombstone")).toBe(false);
    const unread = reconcileUnreadTimelineIds([], nextIds, initialIds);
    expect(unread).toEqual(["reply-a1"]);

    const createdRows = buildTimelineRows(withRemoteReply, "created");
    const latestRows = buildTimelineRows(withRemoteReply, "latest_reply");
    expect(findTimelineJumpTargetIndex(createdRows, unread)).toBe(0);
    expect(findTimelineJumpTargetIndex(latestRows, unread)).toBe(1);
    expect(findTimelineRowIndexByCommentId(latestRows, "reply-a1")).toBe(1);

    // 4. Local WS echo before POST initially appears in unread, then local
    //    acceptance reconciles it out while preserving other unread IDs.
    const afterLocalEchoEntries = [
      ...withRemoteReply,
      comment("reply-local", "2026-06-11T12:05:00Z", "root-a"),
    ];
    const echoIds = collectSettledTimelineEntryIds(afterLocalEchoEntries);
    const unreadAfterEcho = reconcileUnreadTimelineIds(unread, echoIds, nextIds);
    expect(unreadAfterEcho).toEqual(["reply-a1", "reply-local"]);
    const reconciled = reconcileUnreadTimelineIds(
      unreadAfterEcho,
      echoIds,
      echoIds,
      new Set(["reply-local"]),
    );
    expect(reconciled).toEqual(["reply-a1"]);
  });
});
