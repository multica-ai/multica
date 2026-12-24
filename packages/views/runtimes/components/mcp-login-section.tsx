import { useQuery } from "@tanstack/react-query";
import { runtimeMcpLoginsOptions } from "@multica/core/runtimes";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { AlertTriangle } from "@multica/ui/icons";
import { ObjectSection, ObjectSectionCard } from "../../layout/object-page";
import { useT } from "../../i18n";
import { RuntimeCommand } from "./restart-guide";

function canSignIn({ command, warning }: { command: string; warning: string }) {
  return !!command && (!warning || warning === "unencrypted");
}

export function McpLoginSection({
  runtime, ownerId, agents,
}: {
  runtime: AgentRuntime;
  ownerId: string;
  agents: Agent[];
}) {
  const { t } = useT("runtimes");
  const { data } = useQuery(runtimeMcpLoginsOptions(runtime.workspace_id, runtime.id, ownerId));
  if (!data?.length) return null;

  const names = new Map(agents.map((agent) => [agent.id, agent.name]));
  const servers = new Map<string, typeof data>();
  for (const login of data) {
    if (!names.has(login.agent_id)) continue;
    const group = servers.get(login.server) ?? [];
    group.push(login);
    servers.set(login.server, group);
  }
  if (!servers.size) return null;
  const hasCommands = Array.from(servers.values()).some((group) => group.some(canSignIn));

  return (
    <ObjectSection title={t(($) => $.mcp_login.title)} count={servers.size}>
      {hasCommands && (
        <p className="text-caption text-muted-foreground">{t(($) => $.mcp_login.hint)}</p>
      )}
      <ObjectSectionCard>
        {Array.from(servers, ([server, logins]) => (
          <div key={server} className="space-y-2 px-4 py-3">
            <div className="flex items-center gap-2 text-label font-medium">
              <AlertTriangle aria-hidden="true" className="size-4 shrink-0 text-warning" />
              <span className="break-all">{server}</span>
            </div>
            {logins.map(({ agent_id, command, warning }) => (
              <div key={agent_id} className="space-y-1.5 text-caption">
                <p className="break-words text-muted-foreground">{names.get(agent_id)}</p>
                {warning === "unencrypted" && <p>{t(($) => $.mcp_login.unencrypted)}</p>}
                {warning === "keyring" ? (
                  <p>{t(($) => $.mcp_login.keyring)}</p>
                ) : canSignIn({ command, warning }) ? (
                  <RuntimeCommand value={command} />
                ) : (
                  <p>{t(($) => $.mcp_login.unavailable)}</p>
                )}
              </div>
            ))}
          </div>
        ))}
      </ObjectSectionCard>
    </ObjectSection>
  );
}
