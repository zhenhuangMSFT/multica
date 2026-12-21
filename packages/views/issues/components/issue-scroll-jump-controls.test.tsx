import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { IssueScrollJumpControls } from "./issue-scroll-jump-controls";

function makeScrollContainer({
  scrollHeight,
  clientHeight,
  scrollTop,
}: {
  scrollHeight: number;
  clientHeight: number;
  scrollTop: number;
}) {
  const el = document.createElement("div");
  Object.defineProperty(el, "scrollHeight", {
    configurable: true,
    value: scrollHeight,
  });
  Object.defineProperty(el, "clientHeight", {
    configurable: true,
    value: clientHeight,
  });
  Object.defineProperty(el, "scrollTop", {
    configurable: true,
    writable: true,
    value: scrollTop,
  });
  return el;
}

describe("IssueScrollJumpControls", () => {
  it("stays hidden when the issue does not have significant vertical overflow", () => {
    const container = makeScrollContainer({
      scrollHeight: 700,
      clientHeight: 600,
      scrollTop: 0,
    });
    const { container: rendered } = renderWithI18n(
      <IssueScrollJumpControls
        issueId="issue-1"
        scrollContainerEl={container}
        latestEntryId="c-1"
        entryCount={1}
        onJumpToTop={vi.fn()}
        onJumpToLatest={vi.fn()}
      />,
    );
    expect(rendered.firstChild).toBeNull();
  });

  it("shows Top and Latest buttons based on scroll position and invokes callbacks", () => {
    const container = makeScrollContainer({
      scrollHeight: 2400,
      clientHeight: 600,
      scrollTop: 900,
    });
    const onJumpToTop = vi.fn();
    const onJumpToLatest = vi.fn();

    renderWithI18n(
      <IssueScrollJumpControls
        issueId="issue-1"
        scrollContainerEl={container}
        latestEntryId="c-10"
        entryCount={10}
        onJumpToTop={onJumpToTop}
        onJumpToLatest={onJumpToLatest}
      />,
    );

    const topBtn = screen.getByRole("button", { name: /top/i });
    const latestBtn = screen.getByRole("button", { name: /latest/i });

    fireEvent.click(topBtn);
    expect(onJumpToTop).toHaveBeenCalledTimes(1);

    fireEvent.click(latestBtn);
    expect(onJumpToLatest).toHaveBeenCalledTimes(1);
  });

  it("counts live incoming tail updates when away from bottom, but ignores prepended older history", () => {
    const container = makeScrollContainer({
      scrollHeight: 2400,
      clientHeight: 600,
      scrollTop: 200,
    });
    const onJumpToLatest = vi.fn();

    const { rerender } = renderWithI18n(
      <IssueScrollJumpControls
        issueId="issue-1"
        scrollContainerEl={container}
        latestEntryId="c-10"
        entryCount={10}
        onJumpToTop={vi.fn()}
        onJumpToLatest={onJumpToLatest}
      />,
    );

    // Prepending older history increases entryCount while keeping latestEntryId unchanged.
    rerender(
      <IssueScrollJumpControls
        issueId="issue-1"
        scrollContainerEl={container}
        latestEntryId="c-10"
        entryCount={60}
        onJumpToTop={vi.fn()}
        onJumpToLatest={onJumpToLatest}
      />,
    );
    expect(screen.queryByText(/new/i)).toBeNull();

    // A live tail update changes latestEntryId and increases entryCount.
    rerender(
      <IssueScrollJumpControls
        issueId="issue-1"
        scrollContainerEl={container}
        latestEntryId="c-11"
        entryCount={61}
        onJumpToTop={vi.fn()}
        onJumpToLatest={onJumpToLatest}
      />,
    );
    expect(screen.getByRole("button", { name: /1 new/i })).toBeTruthy();

    act(() => {
      fireEvent.click(screen.getByRole("button", { name: /1 new/i }));
    });
    expect(onJumpToLatest).toHaveBeenCalledTimes(1);
    expect(screen.queryByText(/1 new/i)).toBeNull();
  });
});
