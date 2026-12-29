import { BookOpenText, Plug } from "@multica/ui/icons";
import type { ToolCallSemantics } from "./tool-call-semantics";

export function ToolCallIcon({
  call,
  className,
}: {
  call: ToolCallSemantics;
  className?: string;
}) {
  const Icon = call.kind === "skill" ? BookOpenText : Plug;
  return <Icon aria-hidden className={className} />;
}
