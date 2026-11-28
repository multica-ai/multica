"use client";

import { useState } from "react";
import { FolderKanban, MessageSquare, Plus } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import type { Agent } from "@multica/core/types";
import { useModalStore } from "@multica/core/modals";
import { isAgentRuntimeBound } from "@multica/core/agents";
import { toast } from "sonner";
import { useT } from "../../i18n";
import { getProjectFoldersExtension } from "../../extensions";
import { AgentPicker } from "./new-chat-button";

export function ChatCreateMenu({
  agents,
  userId,
  onStart,
  side = "bottom",
}: {
  agents: Agent[];
  userId: string | undefined;
  onStart: (agent: Agent | null) => void;
  side?: "top" | "bottom";
}) {
  const { t } = useT("chat");
  const { t: tLayout } = useT("layout");
  const [pickerOpen, setPickerOpen] = useState(false);
  const foldersExtension = getProjectFoldersExtension();
  const AddFolderMenuItems = foldersExtension?.AddMenuItems;
  const label = t(($) => $.window.new_chat_tooltip);

  const startChat = () => {
    const only = agents[0] ?? null;
    if (agents.length > 1) {
      setPickerOpen(true);
    } else {
      if (only && !isAgentRuntimeBound(only)) {
        toast.error(t(($) => $.input.runtime_required_toast));
        return;
      }
      onStart(only);
    }
  };

  return (
    <span className="relative inline-flex">
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <IconButton
              label={label}
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
            />
          }
        >
          <Plus />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-auto min-w-44">
          <DropdownMenuItem onClick={() => useModalStore.getState().open("create-project")}>
            <FolderKanban className="size-3.5" />
            {tLayout(($) => $.panels.work.new_project)}
          </DropdownMenuItem>
          {AddFolderMenuItems && <AddFolderMenuItems />}
          <DropdownMenuItem onClick={startChat}>
            <MessageSquare className="size-3.5" />
            {label}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <AgentPicker
        agents={agents}
        userId={userId}
        open={pickerOpen}
        onOpenChange={setPickerOpen}
        onSelect={onStart}
        nativeButton={false}
        triggerRender={
          <span
            className="pointer-events-none absolute inset-0"
            aria-hidden="true"
          />
        }
        trigger={null}
        side={side}
        align="end"
      />
    </span>
  );
}
