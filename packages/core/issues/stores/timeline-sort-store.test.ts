// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import { useTimelineSortStore } from "./timeline-sort-store";

describe("useTimelineSortStore", () => {
  beforeEach(() => {
    useTimelineSortStore.setState({ sort: "latest_reply" });
  });

  it("defaults to latest_reply", () => {
    expect(useTimelineSortStore.getState().sort).toBe("latest_reply");
  });

  it("switches between created and latest_reply", () => {
    useTimelineSortStore.getState().setSort("created");
    expect(useTimelineSortStore.getState().sort).toBe("created");

    useTimelineSortStore.getState().setSort("latest_reply");
    expect(useTimelineSortStore.getState().sort).toBe("latest_reply");
  });
});
