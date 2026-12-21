"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Brain } from "lucide-react";
import type {
  IssueAssigneeType,
  RuntimeModel,
  RuntimeModelThinkingLevel,
  UpdateIssueRequest,
} from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { runtimeListOptions, runtimeModelsOptions } from "@multica/core/runtimes";
import { PropRow } from "../../../common/prop-row";
import { findModelCapabilityEntry } from "../../../agents/components/inspector/model-capability";
import { useT } from "../../../i18n";
import {
  PICKER_TRIGGER_CLASS,
  PickerItem,
  PropertyPicker,
} from "./property-picker";

function pickModelEntry(
  models: RuntimeModel[],
  model: string,
  provider: string,
): RuntimeModel | undefined {
  if (model) return findModelCapabilityEntry(models, model, provider);
  if (provider === "codex" || provider === "omp") return undefined;
  return models.find((m) => m.default) ?? models[0];
}

export interface IssueThinkingPickerProps {
  value: string | null | undefined;
  agentDefaultLevel?: string;
  levels: RuntimeModelThinkingLevel[];
  onUpdate: (updates: Partial<UpdateIssueRequest>) => void;
  align?: "start" | "end";
}

export function IssueThinkingPicker({
  value,
  agentDefaultLevel,
  levels,
  onUpdate,
  align = "start",
}: IssueThinkingPickerProps) {
  const { t } = useT("issues");
  const [open, setOpen] = useState(false);

  const current = value ?? "";
  const selected = current ? levels.find((l) => l.value === current) : undefined;
  const agentDefaultEntry = agentDefaultLevel
    ? levels.find((l) => l.value === agentDefaultLevel)
    : undefined;
  const agentDefaultLabel = agentDefaultEntry?.label ?? agentDefaultLevel ?? "";

  const defaultDisplay = agentDefaultLabel
    ? t(($) => $.detail.thinking_agent_default_with_level, {
        level: agentDefaultLabel,
      })
    : t(($) => $.detail.thinking_agent_default);

  const triggerLabel = selected ? selected.label : current || defaultDisplay;

  const select = (next: string | null) => {
    setOpen(false);
    const normalized = next && next.length > 0 ? next : null;
    if (normalized !== (value ?? null)) {
      onUpdate({ thinking_level: normalized });
    }
  };

  return (
    <PropertyPicker
      open={open}
      onOpenChange={setOpen}
      width="w-auto min-w-[14rem] max-w-md"
      align={align}
      tooltip={t(($) => $.detail.thinking_tooltip, { value: triggerLabel })}
      triggerRender={
        <button
          type="button"
          className={PICKER_TRIGGER_CLASS}
          aria-label={t(($) => $.detail.thinking_tooltip, { value: triggerLabel })}
        />
      }
      trigger={
        <>
          <Brain
            className={`size-3.5 shrink-0 ${current ? "text-foreground" : "text-muted-foreground"}`}
            aria-hidden="true"
          />
          <span
            className={`min-w-0 truncate ${current ? "text-foreground" : "text-muted-foreground"}`}
          >
            {triggerLabel}
          </span>
        </>
      }
    >
      {levels.map((l) => (
        <PickerItem
          key={l.value}
          selected={l.value === current}
          onClick={() => select(l.value)}
        >
          <span className="block min-w-0 flex-1 text-left">
            <span className="truncate text-label font-medium">{l.label}</span>
            {l.description && (
              <span className="mt-0.5 block text-micro leading-snug text-muted-foreground">
                {l.description}
              </span>
            )}
          </span>
        </PickerItem>
      ))}

      {current && (
        <button
          type="button"
          onClick={() => select(null)}
          className="mt-1 flex w-full items-center border-t px-3 py-2 text-left text-caption text-muted-foreground transition-colors hover:bg-accent/50"
          title={t(($) => $.detail.thinking_clear_title)}
        >
          {t(($) => $.detail.thinking_clear)}
        </button>
      )}
    </PropertyPicker>
  );
}

/**
 * Per-issue reasoning effort override row for the Issue Detail sidebar.
 *
 * Renders when the assigned agent (or squad leader) exposes supported
 * reasoning levels on its runtime, OR when the issue already has a persisted
 * `thinking_level` (so stale/orphan values can always be seen and cleared).
 */
export function IssueThinkingPropRow({
  assigneeType,
  assigneeId,
  thinkingLevel,
  onUpdate,
}: {
  assigneeType: IssueAssigneeType | null;
  assigneeId: string | null;
  thinkingLevel: string | null | undefined;
  onUpdate: (updates: Partial<UpdateIssueRequest>) => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();

  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: squads = [] } = useQuery(squadListOptions(wsId));
  const { data: runtimes = [] } = useQuery(runtimeListOptions(wsId));

  const targetAgent = (() => {
    if (!assigneeId) return undefined;
    if (assigneeType === "agent") {
      return agents.find((a) => a.id === assigneeId);
    }
    if (assigneeType === "squad") {
      const squad = squads.find((s) => s.id === assigneeId);
      if (!squad?.leader_id) return undefined;
      return agents.find((a) => a.id === squad.leader_id);
    }
    return undefined;
  })();

  const runtime = targetAgent
    ? runtimes.find((r) => r.id === targetAgent.runtime_id)
    : undefined;
  const runtimeOnline = runtime?.status === "online";

  const modelsQuery = useQuery(
    runtimeModelsOptions(runtimeOnline && runtime ? runtime.id : null),
  );

  const models = modelsQuery.data?.models ?? [];
  const entry =
    targetAgent && runtime
      ? pickModelEntry(models, targetAgent.model ?? "", runtime.provider)
      : undefined;
  const levels = entry?.thinking?.supported_levels ?? [];

  if (levels.length === 0 && !thinkingLevel) return null;

  return (
    <PropRow label={t(($) => $.detail.prop_thinking)}>
      <IssueThinkingPicker
        value={thinkingLevel}
        agentDefaultLevel={targetAgent?.thinking_level}
        levels={levels}
        onUpdate={onUpdate}
        align="start"
      />
    </PropRow>
  );
}
