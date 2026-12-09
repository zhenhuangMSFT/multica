import { createContext, useRef, useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";

export type OptionReply = (text: string) => Promise<unknown> | void;
export const OptionReplyContext = createContext<{ send?: OptionReply; disabled?: boolean }>({});

export function parseReplyOptions(body: string): string[] | null {
  const options = body.trimEnd().split(/\r?\n/).map((line) => line.trim());
  if (options.length < 2 || options.length > 6 || new Set(options).size !== options.length) return null;
  return options.every((option) => option.length > 0 && option.length <= 120 &&
    !/[\p{Cc}\p{Cf}<>[\]`]/u.test(option)) ? options : null;
}

export function ReplyOptions({ options, onReply, disabled }: { options: string[]; onReply: OptionReply; disabled?: boolean }) {
  const { t } = useT("editor");
  const locked = useRef(false);
  const [picked, setPicked] = useState<string>();
  const [status, setStatus] = useState<"sending" | "sent" | "failed">();
  async function choose(option: string) {
    if (disabled || locked.current) return;
    locked.current = true;
    setPicked(option);
    setStatus("sending");
    try {
      if (await onReply(option) === false) throw new Error();
      setStatus("sent");
    } catch {
      locked.current = false;
      setStatus("failed");
    }
  }
  return (
    <div className="my-2 flex flex-wrap items-center gap-2">
      {options.map((option) => (
        <Button key={option} type="button" size="sm" variant="outline"
          className="h-auto max-w-full whitespace-normal break-words" disabled={disabled || status === "sent" || status === "sending"}
          onClick={() => void choose(option)}>{option}</Button>
      ))}
      <span role="status" className="text-caption text-muted-foreground">
        {status === "sending" ? t(($) => $.reply_options.sending) : status === "failed" ? t(($) => $.reply_options.failed)
          : status === "sent" ? t(($) => $.reply_options.sent, { option: picked }) : null}
      </span>
    </div>
  );
}
