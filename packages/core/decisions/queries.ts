import {
  infiniteQueryOptions,
  useInfiniteQuery,
  useMutation,
  useQueryClient,
  type InfiniteData,
} from "@tanstack/react-query";
import { api } from "../api";
import { useWorkspaceId } from "../hooks";
import { issueKeys } from "../issues/queries";
import type {
  AnswerDecision,
  DecisionPage,
  DecisionState,
  DismissDecision,
  HelpDecideDecision,
  RequestDecision,
  WithdrawDecision,
} from "./schema";

export const decisionKeys = {
  all: (wsId: string) => ["decisions", wsId] as const,
  list: (wsId: string, userId: string, state: DecisionState) =>
    [...decisionKeys.all(wsId), userId, state] as const,
};

export function decisionListOptions(wsId: string, userId: string, state: DecisionState) {
  return infiniteQueryOptions({
    queryKey: decisionKeys.list(wsId, userId, state),
    queryFn: ({ pageParam }) => api.listDecisions(state, pageParam),
    initialPageParam: "",
    getNextPageParam: (page) => page.next_cursor || undefined,
    enabled: !!wsId && !!userId,
    staleTime: 30_000,
    refetchOnWindowFocus: true,
  });
}

export function countPendingDecisions(data: InfiniteData<DecisionPage> | undefined): {
  count: number;
  hasMore: boolean;
} {
  if (!data || data.pages.length === 0) {
    return { count: 0, hasMore: false };
  }
  const seen = new Set<string>();
  for (const page of data.pages) {
    for (const item of page.items) {
      seen.add(item.id);
    }
  }
  const lastPage = data.pages[data.pages.length - 1];
  return {
    count: seen.size,
    hasMore: Boolean(lastPage?.next_cursor),
  };
}

export function usePendingDecisionCount(wsId: string, userId: string): {
  count: number;
  hasMore: boolean;
} {
  const { data } = useInfiniteQuery(decisionListOptions(wsId, userId, "pending"));
  return countPendingDecisions(data);
}

export function useRequestDecision() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: RequestDecision) => api.requestDecision(data),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: decisionKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
  });
}

export function useAnswerDecision() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: AnswerDecision) => api.answerDecision(data),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: decisionKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
  });
}

export function useDismissDecision() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: DismissDecision) => api.dismissDecision(data),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: decisionKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
  });
}

export function useWithdrawDecision() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: WithdrawDecision) => api.withdrawDecision(data),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: decisionKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
  });
}

export function useHelpDecideDecision() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: HelpDecideDecision) => api.helpDecideDecision(data),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: decisionKeys.all(wsId) });
      void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    },
  });
}
