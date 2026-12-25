"use client";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError, api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import type { AgentRuntime } from "@multica/core/types";
import { cacheAgentResponse } from "@multica/core/workspace/queries";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { useT } from "../../i18n";
import { isDesktopShell } from "../../platform";
import { CliInstallInstructions } from "../steps/cli-install-instructions";
import { ConnectTool, type ConnectView } from "./connect-tool";
import { SetupBack, SetupError, SetupSubmit } from "./setup-card";
import { toolName } from "./tools";

/**
 * The setup flow's "connect a tool" and "create a teammate" where a project
 * chat will be, for a member who has no agent to use there (MUL-11767). The
 * agent is theirs alone: it runs on their computer and their subscription.
 */
export function ConnectOwnAgent({
  wsId,
  title,
  description,
  onCreated,
}: {
  wsId: string;
  title: string;
  description: string;
  onCreated: (agentId: string) => void;
}) {
  const web = !isDesktopShell();
  const [runtime, setRuntime] = useState<AgentRuntime | null>(null);
  if (runtime) {
    return <CreateOwnAgent wsId={wsId} runtime={runtime} onBack={() => setRuntime(null)} onCreated={onCreated} />;
  }
  return (
    <ConnectTool
      wsId={wsId}
      web={web}
      intro={{ title, description }}
      runtimeInstructions={web ? <CliInstallInstructions /> : undefined}
      onConnected={setRuntime}
    >
      {(view) => <Inline {...view} />}
    </ConnectTool>
  );
}

function Inline({ title, description, body, footer, onSubmit }: ConnectView) {
  return (
    <form
      noValidate
      onSubmit={(event) => {
        event.preventDefault();
        onSubmit?.();
      }}
      className="max-w-md"
    >
      <h2 className="text-title-sm font-semibold text-balance">{title}</h2>
      {description && <p className="mt-1 text-body text-pretty text-muted-foreground">{description}</p>}
      <div className="mt-4">{body}</div>
      {footer && <div className="mt-4 flex min-h-8 flex-wrap items-center gap-2">{footer}</div>}
    </form>
  );
}

function CreateOwnAgent({
  wsId,
  runtime,
  onBack,
  onCreated,
}: {
  wsId: string;
  runtime: AgentRuntime;
  onBack: () => void;
  onCreated: (agentId: string) => void;
}) {
  const { t } = useT("onboarding");
  const qc = useQueryClient();
  const person = useAuthStore((s) => s.user?.name ?? "");
  const [name, setName] = useState(() => t(($) => $.setup.teammate.own_name, { name: person }));
  const trimmed = name.trim();
  const create = useMutation({
    mutationFn: () => api.createAgent({ name: trimmed, runtime_id: runtime.id, permission_mode: "private" }),
    onSuccess: (agent) => {
      cacheAgentResponse(qc, wsId, agent);
      onCreated(agent.id);
    },
  });
  const taken = create.error instanceof ApiError && create.error.status === 409;
  return (
    <Inline
      title={t(($) => $.setup.teammate.own_title)}
      description={t(($) => $.setup.teammate.own_description, { tool: toolName(runtime.provider) })}
      onSubmit={() => {
        if (trimmed && !create.isPending) create.mutate();
      }}
      body={
        <div className="space-y-2">
          <Label htmlFor="own-agent-name">{t(($) => $.setup.you.name)}</Label>
          <Input
            id="own-agent-name"
            autoFocus
            value={name}
            maxLength={60}
            onChange={(event) => {
              create.reset();
              setName(event.target.value);
            }}
          />
          <SetupError>
            {create.isError &&
              (taken ? t(($) => $.setup.teammate.name_taken, { name: trimmed }) : t(($) => $.setup.save_failed))}
          </SetupError>
        </div>
      }
      footer={
        <>
          <SetupBack onClick={onBack} disabled={create.isPending} />
          <SetupSubmit pending={create.isPending} disabled={!trimmed}>
            {t(($) => $.setup.teammate.own_create)}
          </SetupSubmit>
        </>
      }
    />
  );
}
