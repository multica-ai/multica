"use client";

import { useState, type ReactNode } from "react";
import { KeyRound, Loader2, Pencil, ShieldCheck } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { ConnectionSection, Fact } from "./connection-section";
import { useT } from "../../i18n";

export function ConnectionCard({
  disclosureTitle, canManage, checking, onCheck, disclosure, endpointFact, environmentName, credentialLabel, hasToken, extraFact, editDialog,
}: {
  disclosureTitle: string; canManage: boolean; checking: boolean; onCheck: () => void;
  disclosure: string; endpointFact: ReactNode; environmentName?: string; credentialLabel?: string; hasToken: boolean;
  extraFact?: ReactNode; editDialog: (close: () => void) => ReactNode;
}) {
  const { t } = useT("runtimes");
  const [editing, setEditing] = useState(false);
  return (
    <ConnectionSection
      title={t(($) => $.managed_connection.page.connection_title)}
      actions={
        canManage ? (
          <>
            <Button
              size="xs"
              variant="outline"
              disabled={checking}
              aria-busy={checking}
              onClick={onCheck}
            >
              {checking && (
                <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" />
              )}
              {t(($) => $.managed_connection.check)}
            </Button>
            <Button size="xs" variant="outline" onClick={() => setEditing(true)}>
              <Pencil aria-hidden="true" />
              {t(($) => $.managed_connection.page.edit)}
            </Button>
          </>
        ) : null
      }
      footer={<DataDisclosure title={disclosureTitle} description={disclosure} />}
    >
      <dl className={cn("grid grid-cols-1 divide-y sm:divide-x sm:divide-y-0", extraFact && environmentName !== undefined ? "sm:grid-cols-4" : "sm:grid-cols-3")}>
        {endpointFact}
        {environmentName !== undefined && <Fact label={t(($) => $.managed_connection.environment)}>{environmentName}</Fact>}
        <Fact label={credentialLabel ?? t(($) => $.managed_connection.connect.token)}>
          <span className="inline-flex items-center gap-1.5">
            <KeyRound
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
            {hasToken ? t(($) => $.managed_connection.page.token_saved) : "—"}
          </span>
        </Fact>
        {extraFact}
      </dl>
      {editing && editDialog(() => setEditing(false))}
    </ConnectionSection>
  );
}

function DataDisclosure({ title, description }: { title: string; description: string }) {
  return (
    <Popover>
      <PopoverTrigger
        render={
          <button
            type="button"
            className="inline-flex items-center gap-1.5 rounded-sm transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
        }
      >
        <ShieldCheck aria-hidden="true" className="size-3.5" />
        {title}
      </PopoverTrigger>
      <PopoverContent align="start" className="w-80 text-caption leading-relaxed">
        {description}
      </PopoverContent>
    </Popover>
  );
}
