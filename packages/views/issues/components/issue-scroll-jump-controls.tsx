"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

/** Minimum vertical overflow (px) before quick-jump controls appear. */
const MIN_OVERFLOW_PX = 240;
/** Distance (px) from top edge considered "at top / description". */
const TOP_THRESHOLD_PX = 160;
/** Distance (px) from bottom edge considered "at latest". */
const BOTTOM_THRESHOLD_PX = 160;

export interface IssueScrollJumpControlsProps {
  /** Current issue id; resets unread-new counter on switch. */
  issueId: string;
  /** The issue detail scroll container; null until mounted. */
  scrollContainerEl: HTMLElement | null;
  /** ID of the newest timeline entry (used to detect live incoming updates). */
  latestEntryId: string | null;
  /** Total timeline entry count (used with latestEntryId to count new arrivals). */
  entryCount: number;
  /** Scroll to top / description. */
  onJumpToTop: () => void;
  /** Scroll to latest activity / bottom. */
  onJumpToLatest: () => void;
  /** True when the desktop sticky composer is pinned at the bottom. */
  stickyComposer?: boolean;
  /** True on mobile viewports (applies chat-launcher clearance). */
  isMobile?: boolean;
  /** True when rendered inside a peek modal (no right-edge minimap). */
  isPeek?: boolean;
  /** Optional override positioning class. */
  className?: string;
}

interface ScrollMetrics {
  scrollable: boolean;
  nearTop: boolean;
  nearBottom: boolean;
}

function measureScroll(el: HTMLElement): ScrollMetrics {
  const overflow = el.scrollHeight - el.clientHeight;
  if (overflow <= MIN_OVERFLOW_PX) {
    return { scrollable: false, nearTop: true, nearBottom: true };
  }
  const nearTop = el.scrollTop <= TOP_THRESHOLD_PX;
  const distanceFromBottom = el.scrollHeight - (el.scrollTop + el.clientHeight);
  const nearBottom = distanceFromBottom <= BOTTOM_THRESHOLD_PX;
  return { scrollable: true, nearTop, nearBottom };
}

export function IssueScrollJumpControls({
  issueId,
  scrollContainerEl,
  latestEntryId,
  entryCount,
  onJumpToTop,
  onJumpToLatest,
  stickyComposer = false,
  isMobile = false,
  isPeek = false,
  className,
}: IssueScrollJumpControlsProps) {
  const { t } = useT("issues");
  const [metrics, setMetrics] = useState<ScrollMetrics>({
    scrollable: false,
    nearTop: true,
    nearBottom: true,
  });
  const [newUpdatesCount, setNewUpdatesCount] = useState(0);

  const nearBottomRef = useRef(metrics.nearBottom);
  nearBottomRef.current = metrics.nearBottom;

  const prevStateRef = useRef<{
    issueId: string;
    latestEntryId: string | null;
    entryCount: number;
  }>({
    issueId,
    latestEntryId,
    entryCount,
  });

  // Track live incoming entries at the tail while scrolled away from bottom.
  // Prepending older history keeps latestEntryId unchanged, so expanding
  // "Load older updates" never triggers a false new-updates badge.
  useEffect(() => {
    const prev = prevStateRef.current;
    prevStateRef.current = { issueId, latestEntryId, entryCount };

    if (prev.issueId !== issueId) {
      setNewUpdatesCount(0);
      return;
    }

    if (
      prev.latestEntryId !== null &&
      latestEntryId !== null &&
      latestEntryId !== prev.latestEntryId &&
      entryCount > prev.entryCount &&
      !nearBottomRef.current
    ) {
      const delta = Math.max(1, entryCount - prev.entryCount);
      setNewUpdatesCount((c) => c + delta);
    }
  }, [issueId, latestEntryId, entryCount]);

  useEffect(() => {
    if (metrics.nearBottom && newUpdatesCount > 0) {
      setNewUpdatesCount(0);
    }
  }, [metrics.nearBottom, newUpdatesCount]);

  useEffect(() => {
    const el = scrollContainerEl;
    if (!el) {
      setMetrics({ scrollable: false, nearTop: true, nearBottom: true });
      return;
    }

    let raf = 0;
    const update = () => {
      raf = 0;
      const next = measureScroll(el);
      setMetrics((prev) =>
        prev.scrollable === next.scrollable &&
        prev.nearTop === next.nearTop &&
        prev.nearBottom === next.nearBottom
          ? prev
          : next,
      );
    };

    const schedule = () => {
      if (raf) return;
      raf = window.requestAnimationFrame(update);
    };

    update();
    el.addEventListener("scroll", schedule, { passive: true });
    const ro =
      typeof ResizeObserver !== "undefined" ? new ResizeObserver(schedule) : null;
    ro?.observe(el);
    if (el.firstElementChild) {
      ro?.observe(el.firstElementChild);
    }

    return () => {
      if (raf) window.cancelAnimationFrame(raf);
      el.removeEventListener("scroll", schedule);
      ro?.disconnect();
    };
  }, [scrollContainerEl, issueId, entryCount]);

  const handleJumpLatest = useCallback(() => {
    setNewUpdatesCount(0);
    onJumpToLatest();
  }, [onJumpToLatest]);

  const showTop = metrics.scrollable && !metrics.nearTop;
  const showLatest =
    (metrics.scrollable && !metrics.nearBottom) || newUpdatesCount > 0;

  if (!showTop && !showLatest) {
    return null;
  }

  return (
    <div
      role="navigation"
      aria-label={t(($) => $.detail.quick_jump_label)}
      style={
        isMobile
          ? { bottom: "calc(1rem + var(--chat-launcher-clearance, 0px))" }
          : undefined
      }
      className={cn(
        "pointer-events-auto absolute z-20 flex items-center gap-0.5 rounded-full border border-border/80 bg-background/95 p-0.5 shadow-md backdrop-blur-sm",
        isMobile
          ? "right-3"
          : cn(
              isPeek ? "right-5" : "right-9",
              stickyComposer ? "bottom-24" : "bottom-5",
            ),
        className,
      )}
    >
      {showTop && (
        <button
          type="button"
          onClick={onJumpToTop}
          title={t(($) => $.detail.jump_to_top_title)}
          aria-label={t(($) => $.detail.jump_to_top_title)}
          className="inline-flex h-7 items-center gap-1 rounded-full px-2.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
          <span>{t(($) => $.detail.jump_to_top)}</span>
        </button>
      )}
      {showTop && showLatest && (
        <span className="h-3.5 w-px bg-border/80" aria-hidden="true" />
      )}
      {showLatest && (
        <button
          type="button"
          onClick={handleJumpLatest}
          title={t(($) => $.detail.jump_to_latest_title)}
          aria-label={
            newUpdatesCount > 0
              ? t(($) => $.detail.jump_to_new_updates, {
                  count: newUpdatesCount,
                })
              : t(($) => $.detail.jump_to_latest_title)
          }
          className={cn(
            "inline-flex h-7 items-center gap-1 rounded-full px-2.5 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
            newUpdatesCount > 0
              ? "bg-primary text-primary-foreground hover:bg-primary/90"
              : "text-muted-foreground hover:bg-accent hover:text-foreground",
          )}
        >
          <ArrowDown className="h-3.5 w-3.5" aria-hidden="true" />
          <span>
            {newUpdatesCount > 0
              ? t(($) => $.detail.jump_to_new_updates, {
                  count: newUpdatesCount,
                })
              : t(($) => $.detail.jump_to_latest)}
          </span>
        </button>
      )}
    </div>
  );
}
