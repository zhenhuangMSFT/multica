import { createContext, useContext, useRef, useState, type ReactNode } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";

export type OptionReply = (text: string) => Promise<unknown> | void;
export const OptionReplyContext = createContext<{ send?: OptionReply; disabled?: boolean; proposalId?: string }>({});

export function parseReplyOptions(body: string): string[] | null {
  const options = body.trimEnd().split(/\r?\n/).map((line) => line.trim().replace(/ +/g, " "));
  if (options.length < 2 || options.length > 6 || new Set(options).size !== options.length) return null;
  return options.every((option) => option.length > 0 && option.length <= 120 &&
    !/[\p{Cc}\p{Cf}<>[\]`]/u.test(option)) ? options : null;
}

type Selection = { picked: string; status: "sending" | "sent" | "failed" };

function useOptionSelections() {
  const locked = useRef(new Set<string>());
  const [selections, setSelections] = useState<Record<string, Selection>>({});
  async function choose(key: string, option: string, onReply: OptionReply) {
    if (locked.current.has(key)) return;
    locked.current.add(key);
    const update = (status: Selection["status"]) => setSelections((prev) => ({ ...prev, [key]: { picked: option, status } }));
    update("sending");
    try {
      if (await onReply(option) === false) throw new Error();
      update("sent");
    } catch {
      locked.current.delete(key);
      update("failed");
    }
  }
  return { selections, choose };
}

const SelectionContext = createContext<ReturnType<typeof useOptionSelections> | null>(null);

export function OptionSelectionScope({ children }: { children: ReactNode }) {
  return <SelectionContext.Provider value={useOptionSelections()}>{children}</SelectionContext.Provider>;
}

export function ReplyOptions({ options, onReply, disabled, blockKey }: {
  options: string[]; onReply: OptionReply; disabled?: boolean; blockKey?: string;
}) {
  const { t } = useT("editor");
  const local = useOptionSelections();
  const scope = useContext(SelectionContext);
  const { selections, choose } = (blockKey && scope) || local;
  const key = blockKey ?? "local";
  const { picked, status } = selections[key] ?? {};
  return (
    <div className="my-2 flex flex-wrap items-center gap-2">
      {options.map((option) => (
        <Button key={option} type="button" size="sm" variant="outline"
          className="h-auto max-w-full whitespace-normal break-words" disabled={disabled || status === "sent" || status === "sending"}
          onClick={() => void choose(key, option, onReply)}>{option}</Button>
      ))}
      <span role="status" className="text-caption text-muted-foreground">
        {status === "sending" ? t(($) => $.reply_options.sending) : status === "failed" ? t(($) => $.reply_options.failed)
          : status === "sent" ? t(($) => $.reply_options.sent, { option: picked }) : null}
      </span>
    </div>
  );
}
