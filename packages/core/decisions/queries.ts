import { infiniteQueryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { useWorkspaceId } from "../hooks";
import { issueKeys } from "../issues/queries";
import type { AnswerDecision, DecisionState, DismissDecision, RequestDecision, WithdrawDecision } from "./schema";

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
