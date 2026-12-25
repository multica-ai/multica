import { Plug } from "@multica/ui/icons";
import { SkillIcon } from "../../skills/lib/skill-icon";
import type { ToolCallSemantics } from "./tool-call-semantics";

export function ToolCallIcon({
  call,
  className,
}: {
  call: ToolCallSemantics;
  className?: string;
}) {
  const Icon = call.kind === "skill" ? SkillIcon : Plug;
  return <Icon aria-hidden className={className} />;
}
