"use client";

import type { Ref } from "react";
import type { WorkspaceLink } from "@multica/core/types";
import { MoreHorizontal } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useT } from "../../i18n";
import { LinkIcon } from "./link-icon";

export function ProjectLinksMenu({ links, onOpen, triggerRef }: {
  links: WorkspaceLink[];
  onOpen: (link: WorkspaceLink) => void;
  triggerRef?: Ref<HTMLButtonElement>;
}) {
  const { t } = useT("settings");
  if (!links.length) return null;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<Button ref={triggerRef} variant="ghost" size="icon-sm" className="shrink-0" aria-label={t(($) => $.links.title)} />}
      >
        <MoreHorizontal />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {links.map((link) => (
          <DropdownMenuItem key={link.id} onClick={() => onOpen(link)}>
            <LinkIcon icon={link.icon} />
            <span className="truncate">{link.name}</span>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
