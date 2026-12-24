// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "@multica/core/types";
import { buildTimelineRows } from "./timeline-thread";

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
});
