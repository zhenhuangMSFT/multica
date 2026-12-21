"use client";

import { useEffect, useRef, useCallback, useMemo, useState } from "react";
import {
  useQuery,
  useQueryClient,
  useMutationState,
} from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type {
  Attachment,
  Comment,
  TimelineEntry,
  Reaction,
} from "@multica/core/types";
import type {
  CommentCreatedPayload,
  CommentUpdatedPayload,
  CommentDeletedPayload,
  CommentResolvedPayload,
  CommentUnresolvedPayload,
  ActivityCreatedPayload,
  ReactionAddedPayload,
  ReactionRemovedPayload,
} from "@multica/core/types";
import {
  DEFAULT_RECENT_TIMELINE_LIMIT,
  issueTimelineOptions,
  issueTimelineRecentOptions,
  issueKeys,
  patchIssueTimelineCaches,
  type TimelineWindowCache,
} from "@multica/core/issues/queries";
import {
  useCreateComment,
  useUpdateComment,
  useDeleteComment,
  useResolveComment,
  useToggleCommentReaction,
  type ToggleCommentReactionVars,
} from "@multica/core/issues/mutations";
import { sortTimelineEntriesAsc } from "@multica/core/issues/timeline-sort";
import {
  unhandledCommentTriggerOutcomes,
  mentionLabelsByTarget,
} from "@multica/core/issues/comment-trigger-outcomes";
import { useWSEvent, useWSReconnect } from "@multica/core/realtime";
import { removeCommentSubtree } from "@multica/core/issues/comment-deletion";
import { toast } from "sonner";
import { useT } from "../../i18n";
import { blockedShortReasonLabel } from "../blocked-trigger-copy";

type TLCache = TimelineEntry[];

function commentToTimelineEntry(c: Comment): TimelineEntry {
  return {
    type: "comment",
    id: c.id,
    actor_type: c.author_type,
    actor_id: c.author_id,
    content: c.content,
    parent_id: c.parent_id,
    created_at: c.created_at,
    updated_at: c.updated_at,
    revision: c.revision,
    comment_type: c.type,
    reactions: c.reactions ?? [],
    attachments: c.attachments ?? [],
    resolved_at: c.resolved_at,
    resolved_by_type: c.resolved_by_type,
    resolved_by_id: c.resolved_by_id,
    source_task_id: c.source_task_id,
    supplements: c.supplements,
    supplement_task_id: c.supplement_task_id,
    supplement_status: c.supplement_status,
    supplement_failure_reason: c.supplement_failure_reason,
    supplement_delivered_at: c.supplement_delivered_at,
    deleted_at: c.deleted_at,
  };
}

function acceptsCommentRevision(
  current: TimelineEntry,
  incoming: Comment,
): boolean {
  return (
    current.revision === undefined ||
    (incoming.revision !== undefined && incoming.revision >= current.revision)
  );
}

type TimelinePatch = (
  old: TimelineEntry[] | undefined,
) => TimelineEntry[] | undefined;

const MAX_BUFFERED_TIMELINE_PATCHES = 200;

function buildCommentSnapshotPatch(
  comment: Comment,
  onMissingRevision: () => void,
): TimelinePatch {
  return (old) =>
    old?.map((entry) => {
      if (entry.id !== comment.id) return entry;
      if (entry.revision !== undefined && comment.revision === undefined) {
        onMissingRevision();
        return entry;
      }
      return acceptsCommentRevision(entry, comment)
        ? {
            ...commentToTimelineEntry(comment),
            actor_name: entry.actor_name,
            actor_avatar_url: entry.actor_avatar_url,
          }
        : entry;
    });
}

export { DEFAULT_RECENT_TIMELINE_LIMIT };

export interface UseIssueTimelineOptions {
  /**
   * When true, initial load fetches only the newest thread-complete window via
   * `?recent=N` and exposes `hasOlder` + `loadAllHistory` to expand on demand.
   * Controlled by the `issue_lengthy_navigation` kill-switch.
   */
  recentWindowEnabled?: boolean;
  recentLimit?: number;
}

export function useIssueTimeline(
  issueId: string,
  userId?: string,
  options?: UseIssueTimelineOptions,
) {
  const { t } = useT("issues");
  const qc = useQueryClient();

  const recentWindowEnabled = options?.recentWindowEnabled ?? false;
  const recentLimit = options?.recentLimit ?? DEFAULT_RECENT_TIMELINE_LIMIT;

  const [expandedAllByIssue, setExpandedAllByIssue] = useState<
    Record<string, boolean>
  >({});
  const [loadingOlder, setLoadingOlder] = useState(false);

  const expandedAll = Boolean(expandedAllByIssue[issueId]);
  const hasFullCache =
    qc.getQueryData<TLCache>(issueKeys.timeline(issueId)) !== undefined;

  const useWindow =
    recentWindowEnabled &&
    !expandedAll &&
    !hasFullCache &&
    typeof api.listTimelineWindow === "function";

  const recentQuery = useQuery({
    ...issueTimelineRecentOptions(issueId, recentLimit),
    enabled: useWindow,
  });

  const fullQuery = useQuery({
    ...issueTimelineOptions(issueId),
    enabled: !useWindow,
  });

  // Monotonic counter incremented whenever a realtime timeline event lands for
  // this issue, so an in-flight `loadAllHistory()` can preserve live entries
  // and reconcile any edits/deletes/reactions that arrived after the server
  // snapshot. `pendingReconcileRef` flags that a realtime event landed while
  // both timeline caches were still pending, so the first resolved snapshot
  // triggers one bounded refresh in case the server snapshot predated the event.
  // `inFlightPatchesRef` buffers realtime patch updaters received while any
  // fetch or reconciliation refresh is in flight and replays them against the
  // settled server response so overlapping events are never overwritten.
  const timelineEventVersionRef = useRef(0);
  const pendingReconcileRef = useRef(false);
  const reconcilingRef = useRef(false);
  const inFlightPatchesRef = useRef<TimelinePatch[]>([]);

  const activeData = useWindow ? recentQuery.data : fullQuery.data;
  const activeFetching = Boolean(
    useWindow ? recentQuery.isFetching : fullQuery.isFetching,
  );
  const activeFetchingRef = useRef(activeFetching);
  activeFetchingRef.current = activeFetching;

  useEffect(() => {
    pendingReconcileRef.current = false;
    reconcilingRef.current = false;
    inFlightPatchesRef.current = [];
  }, [issueId]);

  const applyRealtimePatch = useCallback(
    (patch: TimelinePatch) => {
      timelineEventVersionRef.current += 1;
      const patched = patchIssueTimelineCaches(qc, issueId, patch);
      if (!patched) {
        pendingReconcileRef.current = true;
      }
      if (!patched || activeFetchingRef.current || reconcilingRef.current) {
        if (inFlightPatchesRef.current.length < MAX_BUFFERED_TIMELINE_PATCHES) {
          inFlightPatchesRef.current.push(patch);
        } else {
          pendingReconcileRef.current = true;
        }
      }
    },
    [issueId, qc],
  );

  // When a recent window turns out to contain the entire issue timeline,
  // mirror it into the full cache key so subsequent opens or flag toggles
  // reuse it without a second round-trip (unless an overlapping realtime event
  // still requires reconciling this initial snapshot).
  useEffect(() => {
    if (
      useWindow &&
      recentQuery.data &&
      !recentQuery.data.hasOlder &&
      !pendingReconcileRef.current &&
      inFlightPatchesRef.current.length === 0 &&
      qc.getQueryData<TLCache>(issueKeys.timeline(issueId)) === undefined
    ) {
      qc.setQueryData<TLCache>(
        issueKeys.timeline(issueId),
        recentQuery.data.entries,
      );
    }
  }, [issueId, qc, recentQuery.data, useWindow]);

  useEffect(() => {
    if (activeData === undefined || activeFetching) {
      return;
    }
    reconcilingRef.current = false;

    if (inFlightPatchesRef.current.length > 0) {
      const patches = inFlightPatchesRef.current.splice(0);
      patchIssueTimelineCaches(qc, issueId, (old) => {
        let current = old;
        for (const patch of patches) {
          current = patch(current);
        }
        return current;
      });
    }

    if (pendingReconcileRef.current) {
      pendingReconcileRef.current = false;
      reconcilingRef.current = true;
      qc.invalidateQueries({
        queryKey: useWindow
          ? issueKeys.timelineRecentPrefix(issueId)
          : issueKeys.timeline(issueId),
      });
    }
  }, [activeData, activeFetching, issueId, qc, useWindow]);

  const loading = useWindow ? recentQuery.isLoading : fullQuery.isLoading;
  const hasOlder = useWindow && Boolean(recentQuery.data?.hasOlder);

  const loadAllHistory = useCallback(async () => {
    if (loadingOlder) return;
    setLoadingOlder(true);
    const startVersion = timelineEventVersionRef.current;
    try {
      const fullEntries = await api.listTimeline(issueId);
      const recentCaches = qc.getQueriesData<TimelineWindowCache>({
        queryKey: issueKeys.timelineRecentPrefix(issueId),
      });
      const fullById = new Map(fullEntries.map((e, idx) => [e.id, idx]));
      const mergedEntries = [...fullEntries];
      let appended = false;
      for (const [, data] of recentCaches) {
        if (!data) continue;
        for (const entry of data.entries) {
          const existingIdx = fullById.get(entry.id);
          if (existingIdx === undefined) {
            fullById.set(entry.id, mergedEntries.length);
            mergedEntries.push(entry);
            appended = true;
          } else {
            const existing = mergedEntries[existingIdx]!;
            if (
              entry.revision !== undefined &&
              (existing.revision === undefined ||
                entry.revision > existing.revision)
            ) {
              mergedEntries[existingIdx] = entry;
            }
          }
        }
      }
      const merged = appended
        ? sortTimelineEntriesAsc(mergedEntries)
        : mergedEntries;
      qc.setQueryData<TLCache>(issueKeys.timeline(issueId), merged);
      qc.removeQueries({ queryKey: issueKeys.timelineRecentPrefix(issueId) });
      setExpandedAllByIssue((prev) =>
        prev[issueId] ? prev : { ...prev, [issueId]: true },
      );
      if (timelineEventVersionRef.current !== startVersion) {
        qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
      }
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.detail.load_older_failed),
      );
    } finally {
      setLoadingOlder(false);
    }
  }, [issueId, loadingOlder, qc, t]);

  const timeline = useMemo<TimelineEntry[]>(
    () => (useWindow ? recentQuery.data?.entries : fullQuery.data) ?? [],
    [useWindow, recentQuery.data?.entries, fullQuery.data],
  );

  // Stable mutation handles. TanStack v5 returns a fresh result wrapper from
  // useMutation per render, but the inner mutateAsync / mutate functions are
  // stable. Pull just those so the useCallback identities downstream don't
  // flip on every parent re-render — listing the whole mutation object would
  // defeat React.memo on CommentCard.
  const { mutateAsync: createComment } = useCreateComment(issueId);
  const { mutateAsync: updateComment } = useUpdateComment(issueId);
  const { mutateAsync: deleteCommentAsync } = useDeleteComment(issueId);
  const { mutateAsync: resolveCommentAsync } = useResolveComment(issueId);
  const { mutate: toggleCommentReaction } = useToggleCommentReaction(issueId);

  // Reconnect recovery: invalidate so the next render refetches the full
  // timeline. Cheaper than diffing across a possibly-long disconnect.
  useWSReconnect(
    useCallback(() => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    }, [qc, issueId]),
  );

  // --- WS event handlers ---

  useWSEvent(
    "comment:created",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentCreatedPayload;
        if (comment.issue_id !== issueId) return;
        applyRealtimePatch((old) => {
          const entry = commentToTimelineEntry(comment);
          if (!old) return [entry];
          if (old.some((e) => e.id === comment.id)) return old;
          return sortTimelineEntriesAsc([...old, entry]);
        });
        if (comment.attachments?.length) {
          qc.invalidateQueries({ queryKey: issueKeys.attachments(issueId) });
        }
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  useWSEvent(
    "comment:updated",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentUpdatedPayload;
        if (comment.issue_id !== issueId) return;
        let missingRevision = false;
        applyRealtimePatch(
          buildCommentSnapshotPatch(comment, () => {
            missingRevision = true;
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
        if (comment.deleted_at) {
          qc.setQueryData<Attachment[]>(issueKeys.attachments(issueId), (prev) =>
            prev?.filter((a) => a.comment_id !== comment.id),
          );
        } else if (comment.attachments !== undefined) {
          qc.setQueryData<Attachment[]>(issueKeys.attachments(issueId), (prev) => {
            if (!prev) return prev;
            return [
              ...prev.filter((a) => a.comment_id !== comment.id),
              ...(comment.attachments ?? []),
            ];
          });
        }
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  // Granular handlers for comment:resolved / comment:unresolved. The payload
  // carries the full Comment with the new resolved_at/resolved_by_* fields,
  // which `commentToTimelineEntry` already preserves, so the existing
  // entry can simply be replaced in place. Without these handlers the only
  // path that updated the cache was `useRealtimeSync`'s global invalidate,
  // which forces a full timeline refetch and busts every CommentCard memo.
  useWSEvent(
    "comment:resolved",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentResolvedPayload;
        if (comment.issue_id !== issueId) return;
        let missingRevision = false;
        applyRealtimePatch(
          buildCommentSnapshotPatch(comment, () => {
            missingRevision = true;
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  useWSEvent(
    "comment:unresolved",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentUnresolvedPayload;
        if (comment.issue_id !== issueId) return;
        let missingRevision = false;
        applyRealtimePatch(
          buildCommentSnapshotPatch(comment, () => {
            missingRevision = true;
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  useWSEvent(
    "comment:deleted",
    useCallback(
      (payload: unknown) => {
        const { comment_id, issue_id } = payload as CommentDeletedPayload;
        if (issue_id !== issueId) return;
        // A comment with replies is tombstoned (comment:updated), never
        // removed, so any cached reply of a removed comment is stale: older
        // servers cascaded the delete to every descendant.
        const removedCommentIds = new Set<string>([comment_id]);
        applyRealtimePatch((old) => {
          if (!old) return old;
          const next = removeCommentSubtree(old, comment_id);
          const keptIds = new Set(next.map((e) => e.id));
          for (const e of old) {
            if (e.type === "comment" && !keptIds.has(e.id)) {
              removedCommentIds.add(e.id);
            }
          }
          return next;
        });
        qc.setQueryData<Attachment[]>(issueKeys.attachments(issueId), (prev) =>
          prev?.filter((a) => !a.comment_id || !removedCommentIds.has(a.comment_id)),
        );
        qc.invalidateQueries({ queryKey: issueKeys.attachments(issueId) });
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  useWSEvent(
    "activity:created",
    useCallback(
      (payload: unknown) => {
        const p = payload as ActivityCreatedPayload;
        if (p.issue_id !== issueId) return;
        const entry = p.entry;
        if (!entry || !entry.id) return;
        applyRealtimePatch((old) => {
          if (!old) return [entry];
          if (old.some((e) => e.id === entry.id)) return old;
          return sortTimelineEntriesAsc([...old, entry]);
        });
      },
      [issueId, applyRealtimePatch],
    ),
  );

  useWSEvent(
    "reaction:added",
    useCallback(
      (payload: unknown) => {
        const { reaction, issue_id, comment_revision } = payload as ReactionAddedPayload;
        if (issue_id !== issueId) return;
        let missingRevision = false;
        applyRealtimePatch((old) =>
          old?.map((e) => {
            if (e.id !== reaction.comment_id) return e;
            if (comment_revision === undefined && e.revision !== undefined) {
              missingRevision = true;
              return e;
            }
            if (
              comment_revision !== undefined &&
              e.revision !== undefined &&
              comment_revision < e.revision
            ) return e;
            const existing = e.reactions ?? [];
            if (existing.some((r) => r.id === reaction.id)) return e;
            return {
              ...e,
              revision: comment_revision ?? e.revision,
              reactions: [...existing, reaction],
            };
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  useWSEvent(
    "reaction:removed",
    useCallback(
      (payload: unknown) => {
        const p = payload as ReactionRemovedPayload;
        if (p.issue_id !== issueId) return;
        let missingRevision = false;
        applyRealtimePatch((old) =>
          old?.map((e) => {
            if (e.id !== p.comment_id) return e;
            if (p.comment_revision === undefined && e.revision !== undefined) {
              missingRevision = true;
              return e;
            }
            if (
              p.comment_revision !== undefined &&
              e.revision !== undefined &&
              p.comment_revision < e.revision
            ) return e;
            return {
              ...e,
              revision: p.comment_revision ?? e.revision,
              reactions: (e.reactions ?? []).filter(
                (r) =>
                  !(
                    r.emoji === p.emoji &&
                    r.actor_type === p.actor_type &&
                    r.actor_id === p.actor_id
                  ),
              ),
            };
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
      },
      [qc, issueId, applyRealtimePatch],
    ),
  );

  // --- Mutation functions ---

  // The comment saved, but a mention did not clearly trigger (blocked, or an
  // unknown/future status we must not assume succeeded). Warn instead of a
  // silent no-op (MUL-4525 §2): the comment IS posted, but N explicitly-named
  // targets were not triggered.
  const warnUnhandledTriggers = useCallback(
    (triggerOutcomes: unknown, content?: string) => {
      const unhandled = unhandledCommentTriggerOutcomes(triggerOutcomes);
      if (unhandled.length === 0) return;
      // Name the target when a single mention was refused — the posted comment's
      // markup carries the label the user typed (the wire outcome omits it for
      // enumeration-safety). Several refusals fall back to a count.
      if (unhandled.length === 1) {
        const outcome = unhandled[0]!;
        const name = mentionLabelsByTarget(content ?? "").get(
          `${outcome.target_type}:${outcome.target_id}`,
        );
        if (name) {
          toast.warning(
            t(($) => $.comment.posted_partial_trigger_named, {
              name,
              reason: blockedShortReasonLabel(outcome.reason_code, t),
            }),
          );
          return;
        }
      }
      toast.warning(
        t(($) => $.comment.posted_partial_trigger, { count: unhandled.length }),
      );
    },
    [t],
  );

  // Returns true on success, false on failure. The composer keeps the user's
  // text (editor locked + button spinning) until this settles and clears only
  // on success — so a slow send no longer leaves the box full next to an
  // already-posted comment, and a failed send keeps the draft.
  const submitComment = useCallback(
    async (content: string, attachmentIds?: string[], suppressAgentIds?: string[], steerTaskIds?: string[]): Promise<string | false> => {
      if (!content.trim() || !userId) return false;
      try {
        const comment = await createComment({ content, attachmentIds, suppressAgentIds, steerTaskIds });
        warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
        return comment.id;
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.comment.send_failed),
        );
        return false;
      }
    },
    [userId, createComment, warnUnhandledTriggers, t],
  );

  const submitReply = useCallback(
    async (parentId: string, content: string, attachmentIds?: string[], suppressAgentIds?: string[], steerTaskIds?: string[]): Promise<string | false> => {
      if (!content.trim() || !userId) return false;
      try {
        const comment = await createComment({
          content,
          type: "comment",
          parentId,
          attachmentIds,
          suppressAgentIds,
          steerTaskIds,
        });
        warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
        return comment.id;
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.comment.send_reply_failed),
        );
        return false;
      }
    },
    [userId, createComment, warnUnhandledTriggers, t],
  );

  const editComment = useCallback(
    async (commentId: string, content: string, attachmentIds: string[], suppressAgentIds?: string[], contentBase?: string) => {
      const comment = await updateComment({
        commentId,
        content,
        attachmentIds,
        suppressAgentIds,
        contentBase,
      });
      warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
    },
    [updateComment, warnUnhandledTriggers],
  );

  const deleteComment = useCallback(
    async (commentId: string) => {
      try {
        await deleteCommentAsync(commentId);
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.comment.delete_failed),
        );
      }
    },
    [deleteCommentAsync, t],
  );

  const toggleResolveComment = useCallback(
    async (commentId: string, resolved: boolean) => {
      try {
        await resolveCommentAsync({ commentId, resolved });
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : resolved
              ? t(($) => $.comment.resolve.resolve_failed)
              : t(($) => $.comment.resolve.unresolve_failed),
        );
      }
    },
    [resolveCommentAsync, t],
  );

  // --- Optimistic UI for comment reactions ---
  // Derive at render time from pending mutation variables instead of writing
  // temp data into the cache (which would race with WS events).

  const pendingReactionVars = useMutationState({
    filters: {
      mutationKey: ["toggleCommentReaction", issueId],
      status: "pending",
    },
    select: (m) =>
      m.state.variables as ToggleCommentReactionVars | undefined,
  });

  const optimisticTimeline = useMemo(() => {
    if (pendingReactionVars.length === 0) return timeline;

    return timeline.map((entry) => {
      const pendingForEntry = pendingReactionVars.filter(
        (v) => v && v.commentId === entry.id,
      );
      if (pendingForEntry.length === 0) return entry;

      let reactions = entry.reactions ?? [];
      for (const vars of pendingForEntry) {
        if (!vars) continue;
        if (vars.existing) {
          reactions = reactions.filter((r) => r.id !== vars.existing!.id);
        } else {
          const alreadyExists = reactions.some(
            (r) =>
              r.emoji === vars.emoji &&
              r.actor_type === "member" &&
              r.actor_id === userId,
          );
          if (!alreadyExists) {
            reactions = [
              ...reactions,
              {
                id: `optimistic-${vars.emoji}`,
                comment_id: vars.commentId,
                actor_type: "member",
                actor_id: userId ?? "",
                emoji: vars.emoji,
                created_at: "",
              },
            ];
          }
        }
      }
      return { ...entry, reactions };
    });
  }, [timeline, pendingReactionVars, userId]);

  // toggleReaction reads from a ref so its identity does not change with
  // every WS event. Without this every memoized CommentCard down-tree would
  // re-render on each timeline mutation, defeating the React.memo cost
  // savings on long timelines (#1968).
  const timelineRef = useRef(timeline);
  useEffect(() => {
    timelineRef.current = timeline;
  }, [timeline]);

  const toggleReaction = useCallback(
    async (commentId: string, emoji: string) => {
      if (!userId) return;
      const entry = timelineRef.current.find((e) => e.id === commentId);
      const existing: Reaction | undefined = (entry?.reactions ?? []).find(
        (r) =>
          r.emoji === emoji &&
          r.actor_type === "member" &&
          r.actor_id === userId,
      );
      toggleCommentReaction({ commentId, emoji, existing });
    },
    [userId, toggleCommentReaction],
  );

  return {
    timeline: optimisticTimeline,
    loading,
    hasOlder,
    loadingOlder,
    loadAllHistory,
    submitComment,
    submitReply,
    editComment,
    deleteComment,
    toggleResolveComment,
    toggleReaction,
  };
}
