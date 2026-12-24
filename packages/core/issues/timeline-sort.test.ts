// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "../types";
import { threadLatestActivityAt } from "./timeline-sort";

function comment(
  id: string,
  createdAt: string,
  overrides: Partial<TimelineEntry> = {},
): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "user-1",
    content: id,
    parent_id: null,
    created_at: createdAt,
    updated_at: createdAt,
    comment_type: "comment",
    ...overrides,
  } as TimelineEntry;
}

describe("threadLatestActivityAt", () => {
  it("returns the root slot when there are no replies", () => {
    const root = comment("root-1", "2026-06-11T10:00:00Z");
    expect(threadLatestActivityAt(root, [])).toEqual({
      created_at: "2026-06-11T10:00:00Z",
      id: "root-1",
    });
  });

  it("returns the latest non-deleted reply slot", () => {
    const root = comment("root-1", "2026-06-11T10:00:00Z");
    const r1 = comment("r1", "2026-06-11T10:15:00Z", { parent_id: "root-1" });
    const r2 = comment("r2", "2026-06-11T10:45:00Z", { parent_id: "root-1" });
    expect(threadLatestActivityAt(root, [r2, r1])).toEqual({
      created_at: "2026-06-11T10:45:00Z",
      id: "r2",
    });
  });

  it("ignores deleted replies and falls back to the newest live reply or root", () => {
    const root = comment("root-1", "2026-06-11T10:00:00Z");
    const live = comment("r1", "2026-06-11T10:10:00Z", { parent_id: "root-1" });
    const deleted = comment("r2", "2026-06-11T11:00:00Z", {
      parent_id: "root-1",
      deleted_at: "2026-06-11T11:05:00Z",
    });
    expect(threadLatestActivityAt(root, [live, deleted])).toEqual({
      created_at: "2026-06-11T10:10:00Z",
      id: "r1",
    });
    expect(threadLatestActivityAt(root, [deleted])).toEqual({
      created_at: "2026-06-11T10:00:00Z",
      id: "root-1",
    });
  });

  it("ignores updated_at, resolved_at, and reactions", () => {
    const root = comment("root-1", "2026-06-11T10:00:00Z", {
      updated_at: "2026-06-11T18:00:00Z",
      resolved_at: "2026-06-11T19:00:00Z",
    });
    const reply = comment("r1", "2026-06-11T10:30:00Z", {
      parent_id: "root-1",
      updated_at: "2026-06-11T20:00:00Z",
      resolved_at: "2026-06-11T21:00:00Z",
    });
    expect(threadLatestActivityAt(root, [reply])).toEqual({
      created_at: "2026-06-11T10:30:00Z",
      id: "r1",
    });
  });

  it("breaks created_at ties deterministically by id", () => {
    const root = comment("a", "2026-06-11T10:00:00Z");
    const r1 = comment("b", "2026-06-11T10:00:00Z", { parent_id: "a" });
    const r2 = comment("c", "2026-06-11T10:00:00Z", { parent_id: "a" });
    expect(threadLatestActivityAt(root, [r2, r1])).toEqual({
      created_at: "2026-06-11T10:00:00Z",
      id: "c",
    });
  });
});
