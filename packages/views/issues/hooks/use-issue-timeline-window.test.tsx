import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook, act, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import type { TimelineEntry } from "@multica/core/types";
import { issueKeys } from "@multica/core/issues/queries";

const apiMocks = vi.hoisted(() => ({
  listTimeline: vi.fn(),
  listTimelineWindow: vi.fn(),
}));

const wsHandlers = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock("@multica/core/api", () => ({
  api: {
    listTimeline: apiMocks.listTimeline,
    listTimelineWindow: apiMocks.listTimelineWindow,
  },
}));

vi.mock("@multica/core/issues/mutations", () => ({
  useCreateComment: () => ({ mutateAsync: vi.fn(), mutate: vi.fn(), isPending: false }),
  useUpdateComment: () => ({ mutateAsync: vi.fn(), mutate: vi.fn(), isPending: false }),
  useDeleteComment: () => ({ mutateAsync: vi.fn(), mutate: vi.fn(), isPending: false }),
  useResolveComment: () => ({ mutateAsync: vi.fn(), mutate: vi.fn(), isPending: false }),
  useToggleCommentReaction: () => ({ mutateAsync: vi.fn(), mutate: vi.fn(), isPending: false }),
}));

vi.mock("@multica/core/realtime", () => ({
  useWSEvent: (event: string, handler: (payload: unknown) => void) => {
    wsHandlers.set(event, handler);
  },
  useWSReconnect: vi.fn(),
}));

vi.mock("sonner", () => ({
  toast: { error: vi.fn(), warning: vi.fn() },
}));

vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (selector: (dict: Record<string, Record<string, string>>) => string) =>
      selector({ detail: { load_older_failed: "Failed to load older updates" } }),
  }),
}));

import { useIssueTimeline } from "./use-issue-timeline";

function makeEntry(id: string, createdAt: string): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "user-1",
    content: `body-${id}`,
    parent_id: null,
    created_at: createdAt,
    updated_at: createdAt,
    comment_type: "comment",
  };
}

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
    },
  });
}

describe("useIssueTimeline recent window cache isolation", () => {
  beforeEach(() => {
    wsHandlers.clear();
    apiMocks.listTimeline.mockReset();
    apiMocks.listTimelineWindow.mockReset();
  });

  it("preserves hasOlder across unmount/remount with a warm cache and expands cleanly", async () => {
    const older = makeEntry("c-1", "2026-01-01T00:00:00Z");
    const newer = makeEntry("c-2", "2026-01-02T00:00:00Z");
    apiMocks.listTimelineWindow.mockResolvedValue({ entries: [newer], hasOlder: true });
    apiMocks.listTimeline.mockResolvedValue([older, newer]);

    const qc = makeClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const first = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );
    await waitFor(() => expect(first.result.current.hasOlder).toBe(true));
    expect(first.result.current.timeline.map((e) => e.id)).toEqual(["c-2"]);
    // Full timeline key must NOT be polluted by partial rows.
    expect(qc.getQueryData(issueKeys.timeline("issue-1"))).toBeUndefined();

    first.unmount();

    // Reopen the same issue with the warm cache (staleTime: Infinity).
    const second = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );
    expect(second.result.current.hasOlder).toBe(true);
    expect(second.result.current.timeline.map((e) => e.id)).toEqual(["c-2"]);
    expect(apiMocks.listTimelineWindow).toHaveBeenCalledTimes(1);

    await act(async () => {
      await second.result.current.loadAllHistory();
    });
    expect(second.result.current.hasOlder).toBe(false);
    expect(second.result.current.timeline.map((e) => e.id)).toEqual(["c-1", "c-2"]);
  });

  it("switches to full timeline when kill-switch turns off with a warm recent cache", async () => {
    const older = makeEntry("c-1", "2026-01-01T00:00:00Z");
    const newer = makeEntry("c-2", "2026-01-02T00:00:00Z");
    apiMocks.listTimelineWindow.mockResolvedValue({ entries: [newer], hasOlder: true });
    apiMocks.listTimeline.mockResolvedValue([older, newer]);

    const qc = makeClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result, rerender } = renderHook(
      ({ enabled }: { enabled: boolean }) =>
        useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: enabled }),
      { initialProps: { enabled: true }, wrapper },
    );
    await waitFor(() => expect(result.current.hasOlder).toBe(true));

    // Flip kill-switch OFF while recent cache is warm.
    rerender({ enabled: false });
    await waitFor(() =>
      expect(result.current.timeline.map((e) => e.id)).toEqual(["c-1", "c-2"]),
    );
    expect(result.current.hasOlder).toBe(false);
    expect(apiMocks.listTimeline).toHaveBeenCalledTimes(1);
  });

  it("patches recent cache on comment:created without creating a bogus full cache", async () => {
    const newer = makeEntry("c-2", "2026-01-02T00:00:00Z");
    apiMocks.listTimelineWindow.mockResolvedValue({ entries: [newer], hasOlder: true });

    const qc = makeClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.hasOlder).toBe(true));

    act(() => {
      wsHandlers.get("comment:created")?.({
        comment: {
          id: "c-3",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "user-1",
          content: "live comment",
          parent_id: null,
          created_at: "2026-01-03T00:00:00Z",
          updated_at: "2026-01-03T00:00:00Z",
          type: "comment",
        },
      });
    });

    await waitFor(() =>
      expect(result.current.timeline.map((e) => e.id)).toEqual(["c-2", "c-3"]),
    );
    expect(result.current.hasOlder).toBe(true);
    expect(qc.getQueryData(issueKeys.timeline("issue-1"))).toBeUndefined();
  });

  it("does not fabricate a 1-row full cache when a live event arrives before the initial window resolves", async () => {
    let resolveWindow!: (value: { entries: TimelineEntry[]; hasOlder: boolean }) => void;
    apiMocks.listTimelineWindow.mockReturnValue(
      new Promise<{ entries: TimelineEntry[]; hasOlder: boolean }>((resolve) => {
        resolveWindow = resolve;
      }),
    );

    const qc = makeClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );

    // Live comment arrives while initial window request is still pending.
    act(() => {
      wsHandlers.get("comment:created")?.({
        comment: {
          id: "c-live",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "user-1",
          content: "arrived during load",
          parent_id: null,
          created_at: "2026-01-03T00:00:00Z",
          updated_at: "2026-01-03T00:00:00Z",
          type: "comment",
        },
      });
    });

    // Full key must remain undefined so the pending recent window is not bypassed.
    expect(qc.getQueryData(issueKeys.timeline("issue-1"))).toBeUndefined();

    // The first server snapshot predated c-live and returns ONLY c-2.
    // Hold the second (reconciliation) response so we can emit a second live
    // comment (c-live-b) while that refresh is in flight, then resolve the
    // second response with ONLY [c-2, c-live] (predating c-live-b).
    const newer = makeEntry("c-2", "2026-01-02T00:00:00Z");
    const liveA = makeEntry("c-live", "2026-01-03T00:00:00Z");
    let resolveReconcile!: (val: { entries: TimelineEntry[]; hasOlder: boolean }) => void;
    apiMocks.listTimelineWindow.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveReconcile = resolve;
      }),
    );

    await act(async () => {
      resolveWindow({ entries: [newer], hasOlder: true });
    });

    await waitFor(() => expect(apiMocks.listTimelineWindow).toHaveBeenCalledTimes(2));

    // Comment B arrives while the reconciliation refresh is in flight.
    act(() => {
      wsHandlers.get("comment:created")?.({
        comment: {
          id: "c-live-b",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "user-1",
          content: "arrived during reconciliation refresh",
          parent_id: null,
          created_at: "2026-01-04T00:00:00Z",
          updated_at: "2026-01-04T00:00:00Z",
          type: "comment",
        },
      });
    });

    // Second response contains c-2 and c-live (A) but NOT c-live-b (B).
    // Replaying buffered in-flight patches must keep all three without starting a third fetch.
    await act(async () => {
      resolveReconcile({ entries: [newer, liveA], hasOlder: true });
    });

    await waitFor(() =>
      expect(result.current.timeline.map((e) => e.id)).toEqual([
        "c-2",
        "c-live",
        "c-live-b",
      ]),
    );
    expect(result.current.hasOlder).toBe(true);
    expect(apiMocks.listTimelineWindow).toHaveBeenCalledTimes(2);
  });

  it("preserves live reactions that arrive while loadAllHistory is in flight", async () => {
    const older: TimelineEntry = {
      ...makeEntry("c-1", "2026-01-01T00:00:00Z"),
      revision: 1,
      reactions: [],
    };
    const newer: TimelineEntry = {
      ...makeEntry("c-2", "2026-01-02T00:00:00Z"),
      revision: 1,
      reactions: [],
    };
    apiMocks.listTimelineWindow.mockResolvedValue({
      entries: [newer],
      hasOlder: true,
    });

    let resolveFull!: (entries: TimelineEntry[]) => void;
    apiMocks.listTimeline.mockReturnValueOnce(
      new Promise<TimelineEntry[]>((resolve) => {
        resolveFull = resolve;
      }),
    );

    const qc = makeClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.hasOlder).toBe(true));

    // Start expanding full history (deferred).
    let expandPromise!: Promise<void>;
    act(() => {
      expandPromise = result.current.loadAllHistory();
    });

    // While listTimeline is in flight, a reaction lands on c-2 (revision 1 -> 2).
    const reaction = {
      id: "r-1",
      comment_id: "c-2",
      emoji: "👍",
      actor_type: "member" as const,
      actor_id: "user-1",
      created_at: "2026-01-03T00:00:00Z",
    };
    act(() => {
      wsHandlers.get("reaction:added")?.({
        issue_id: "issue-1",
        reaction,
        comment_revision: 2,
      });
    });

    // Server returns its earlier snapshot (c-2 still at revision 1, no reactions),
    // and the follow-up reconciliation fetch returns revision 2 with the reaction.
    const newerWithReaction: TimelineEntry = {
      ...newer,
      revision: 2,
      reactions: [reaction],
    };
    apiMocks.listTimeline.mockResolvedValue([older, newerWithReaction]);

    await act(async () => {
      resolveFull([older, newer]);
      await expandPromise;
    });

    expect(result.current.hasOlder).toBe(false);
    const c2 = result.current.timeline.find((e) => e.id === "c-2");
    expect(c2?.revision).toBe(2);
    expect(c2?.reactions?.map((r) => r.id)).toEqual(["r-1"]);
    await waitFor(() => expect(apiMocks.listTimeline).toHaveBeenCalledTimes(2));
  });

  it("preserves live comments that arrive while loadAllHistory is in flight", async () => {
    const older = makeEntry("c-1", "2026-01-01T00:00:00Z");
    const newer = makeEntry("c-2", "2026-01-02T00:00:00Z");
    apiMocks.listTimelineWindow.mockResolvedValue({ entries: [newer], hasOlder: true });

    let resolveFull!: (entries: TimelineEntry[]) => void;
    apiMocks.listTimeline.mockReturnValueOnce(
      new Promise<TimelineEntry[]>((resolve) => {
        resolveFull = resolve;
      }),
    );

    const qc = makeClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.hasOlder).toBe(true));

    // Start expanding full history (deferred).
    let expandPromise!: Promise<void>;
    act(() => {
      expandPromise = result.current.loadAllHistory();
    });

    // While listTimeline is in flight, a brand-new live comment arrives.
    act(() => {
      wsHandlers.get("comment:created")?.({
        comment: {
          id: "c-3",
          issue_id: "issue-1",
          author_type: "member",
          author_id: "user-1",
          content: "live during expand",
          parent_id: null,
          created_at: "2026-01-03T00:00:00Z",
          updated_at: "2026-01-03T00:00:00Z",
          type: "comment",
        },
      });
    });

    // Server returns its earlier snapshot without c-3; also prepare refetch mock.
    const liveEntry = makeEntry("c-3", "2026-01-03T00:00:00Z");
    apiMocks.listTimeline.mockResolvedValue([older, newer, liveEntry]);

    await act(async () => {
      resolveFull([older, newer]);
      await expandPromise;
    });

    expect(result.current.hasOlder).toBe(false);
    expect(result.current.timeline.map((e) => e.id)).toEqual(["c-1", "c-2", "c-3"]);
  });

  it("evicts deleted comment attachments from issueAttachments cache on comment:deleted", async () => {
    const newer = makeEntry("c-2", "2026-01-02T00:00:00Z");
    apiMocks.listTimelineWindow.mockResolvedValue({ entries: [newer], hasOlder: true });

    const qc = makeClient();
    qc.setQueryData(issueKeys.attachments("issue-1"), [
      { id: "att-keep", comment_id: "c-old", filename: "keep.md" },
      { id: "att-del", comment_id: "c-2", filename: "deleted.md" },
    ]);
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(
      () => useIssueTimeline("issue-1", "user-1", { recentWindowEnabled: true }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.hasOlder).toBe(true));

    act(() => {
      wsHandlers.get("comment:deleted")?.({
        comment_id: "c-2",
        issue_id: "issue-1",
      });
    });

    expect(
      (qc.getQueryData(issueKeys.attachments("issue-1")) as Array<{ id: string }>)?.map(
        (a) => a.id,
      ),
    ).toEqual(["att-keep"]);
  });
});
