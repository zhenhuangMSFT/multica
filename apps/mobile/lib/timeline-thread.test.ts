// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { coalesceTimelineRows } from "./timeline-coalesce";
import {
  buildTimelineRows,
  collectTimelineItemIds,
  countIncomingTimelineItems,
  findTimelineRowIndexByCommentId,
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

function activity(id: string, createdAt: string): TimelineEntry {
  return {
    type: "activity",
    id,
    actor_type: "member",
    actor_id: "user-1",
    action: "status_changed",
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

  it("detects incoming replies by ID even when row count stays unchanged and locates moved rows", () => {
    const before = buildTimelineRows(
      [
        comment("root-a", "2026-06-11T10:00:00Z"),
        comment("root-b", "2026-06-11T11:00:00Z"),
      ],
      "latest_reply",
    );
    const seenIds = collectTimelineItemIds(before);

    const after = buildTimelineRows(
      [
        comment("root-a", "2026-06-11T10:00:00Z"),
        comment("root-b", "2026-06-11T11:00:00Z"),
        comment("reply-a1", "2026-06-11T12:00:00Z", "root-a"),
      ],
      "latest_reply",
    );
    // Row count stayed 2, but root-a moved below root-b.
    expect(after.length).toBe(before.length);
    expect(after.map((r) => r.entry.id)).toEqual(["root-b", "root-a"]);

    const nextIds = collectTimelineItemIds(after);
    // Remote reply is detected as 1 incoming item.
    expect(countIncomingTimelineItems(nextIds, seenIds)).toBe(1);
    // Locally accepted reply is excluded from the remote "new" chip count.
    expect(
      countIncomingTimelineItems(nextIds, seenIds, new Set(["reply-a1"])),
    ).toBe(0);
    // Local scroll-follow locates the moved containing row at index 1.
    expect(findTimelineRowIndexByCommentId(after, "reply-a1")).toBe(1);
  });
});
