"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { shortcutMatchesEvent, useShortcut } from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { api, ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { ChatSession } from "@multica/core/types";
import {
  AlarmClock,
  AlertTriangle,
  ArrowLeft,
  ArrowUp,
  AtSign,
  Bell,
  Check,
  ChevronDown,
  ChevronRight,
  CornerUpLeft,
  Hash,
  Lock,
  MessagesSquare,
  MoreHorizontal,
  PanelRight,
  Plus,
  Users,
  X,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";

import { toast } from "sonner";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import { CollapsedNavTrigger } from "../../layout/page-header";
import { RichContent } from "../../rich-content";
import { ChatConversationBody } from "../../chat/components/chat-conversation-body";
import { useChatConversation } from "../../chat/components/use-chat-conversation";
import { useSuppressChatFab } from "../../chat/floating-chat-visibility";
import { ProjectRunningAgentsPill } from "./project-running-agents-pill";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { CheckinInstructionsPage } from "./project-checkin-instructions";
import { ProjectCheckinSection } from "./project-checkin-control";
import { ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";
import type { ProjectWorkbenchChatProps } from "./project-workbench-chat";
import type english from "../../locales/en/projects.json";

type Message = Awaited<
  ReturnType<typeof api.getProjectChannel>
>["messages"][number];
type Draft = {
  body: string;
  quote?: Message;
  excerpt?: string;
  broadcast?: boolean;
  lead?: string;
  mentionedLead?: { id: string; name: string };
  supplement?: string;
  request?: string;
  visibility?: string;
};
type Private = { session: ChatSession; seed?: string; origin?: string };
type Label = keyof typeof english.channel;
const live = new Set([
  "running",
  "dispatched",
  "queued",
  "waiting_local_directory",
  "deferred",
]);
const meta = "flex items-center gap-1.5 text-caption text-muted-foreground";

// Match the complete, literal display name (including spaces). Han text may
// touch either edge, but emails and longer handles must not invoke the lead.
function mentionsLead(text: string, name: string) {
  const tag = "@" + name;
  for (let i = text.indexOf(tag); i !== -1; i = text.indexOf(tag, i + 1)) {
    if (
      !/[\w.+-]/.test(text[i - 1] ?? "") &&
      !/[\w-]/.test(text[i + tag.length] ?? "")
    ) return true;
  }
  return false;
}

function PrivateChat({
  room,
  share,
  visible,
}: {
  room: Private;
  share: (text: string) => void;
  visible: boolean;
}) {
  const ws = useWorkspaceId();
  const { data: agents } = useQuery(agentListOptions(ws));
  const { t } = useT("projects");
  const conversation = useChatConversation({
    agent: agents?.find((a) => a.id === room.session.agent_id) ?? null,
    sessionId: room.session.id,
    isActive: visible,
    keepMessagesLoaded: true,
  });
  const seeded = useRef(false);
  const insert = conversation.insertIntoDraft;
  useEffect(() => {
    if (room.seed && !seeded.current) {
      seeded.current = true;
      insert(room.seed);
    }
  }, [insert, room.seed]);
  const last = conversation.messages.at(-1);
  const area = useRef<HTMLDivElement>(null);
  return (
    <div ref={area} className="flex min-h-0 flex-1 flex-col">
      <ChatConversationBody
        conversation={conversation}
        emptyState={
          <div className="m-auto flex items-center gap-2 text-label text-muted-foreground">
            <Lock className="size-4" />
            {t(($) => $.channel.onlyMe)}
          </div>
        }
        beforeQueueSlot={
          last ? (
            <Button
              size="xs"
              variant="ghost"
              onClick={() => {
                const selection = window.getSelection();
                share(
                  (selection?.anchorNode &&
                    area.current?.contains(selection.anchorNode) &&
                    selection.toString().trim()) ||
                    last.content,
                );
              }}
            >
              <ArrowUp />
              {t(($) => $.channel.share)}
            </Button>
          ) : null
        }
      />
    </div>
  );
}

function ChannelCheckin({ project, owner }: Pick<ProjectWorkbenchChatProps, "project"> & { owner: boolean }) {
  const { t } = useT("projects");
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<string>();
  return (
    <Popover onOpenChange={(open) => { if (!open) setEditing(false); }}>
      <PopoverTrigger render={<Button variant="ghost" size="icon-xs" aria-label={t(($) => $.wakeup.short_checkin)} />}>
        <AlarmClock />
      </PopoverTrigger>
      <PopoverContent align="end" className="max-h-[var(--available-height)] w-[min(360px,var(--available-width))] overflow-y-auto p-0">
        {editing ? (
          <CheckinInstructionsPage
            projectId={project.id}
            leadId={project.lead_agent_id}
            sessionId={project.channel_checkin ? project.id : project.chat_session_id ?? ""}
            startFresh={!project.channel_checkin}
            draft={draft}
            onDraftChange={setDraft}
            onBack={() => setEditing(false)}
          />
        ) : (
          <ProjectCheckinSection
            project={project}
            canRun={project.channel_checkin || owner}
            instructionsDraft={draft}
            onEditInstructions={() => setEditing(true)}
          />
        )}
      </PopoverContent>
    </Popover>
  );
}

export function ProjectChannel({
  project,
  legacy,
  onSwapLeadAgent,
  swappingLead,
  visible = true,
  menu,
  toggleRef,
  onToggleRightPanel,
}: ProjectWorkbenchChatProps & { legacy: ReactNode }) {
  const ws = useWorkspaceId(),
    me = useAuthStore((s) => s.user?.id);
  const { t } = useT("projects");
  const sendShortcut = useShortcut("send");
  const label = (key: Label) => t(($) => $.channel[key]);
  const qc = useQueryClient();
  const options = chatSessionsOptions(ws);
  const { data: sessions = [] } = useQuery(options);
  const { data: agents = [] } = useQuery(agentListOptions(ws));
  const owner = !!me && me === project.chat_session_owner_id;
  const [room, chat] = useState<Private | "legacy" | null>(null);
  const [choosing, pick] = useState<Draft | null>(null);
  const [share, publish] = useState<string | null>(null);
  // Only keep a draft across the in-app Create Agent round trip. Never
  // put conversation text in a return URL or persistent browser storage.
  const draftKey = ["project-channel-return", ws, project.id, me];
  const [resume] = useState(() =>
    qc.getQueryData<{ thread: string; drafts: Record<string, Draft> }>(draftKey),
  );
  useEffect(() => {
    if (resume) qc.removeQueries({ queryKey: ["project-channel-return", ws, project.id, me] });
  }, [qc, resume, ws, project.id, me]);
  const [thread, setThread] = useState(resume?.thread ?? "");
  const [listing, list] = useState(false),
    [find, search] = useState("");
  const [mine, filter] = useState(false),
    [unread, only] = useState(false);
  const [swap, confirmSwap] = useState("");
  const [drafts, save] = useState<Record<string, Draft>>(resume?.drafts ?? {});
  const feed = useRef<HTMLDivElement>(null),
    box = useRef<HTMLTextAreaElement>(null);
  const positions = useRef(new Map<string, number>());
  const target = useRef("");
  const [newest, setNewest] = useState(false);
  const queryKey = ["project-channel", ws, project.id, me];
  const channel = useQuery({
    queryKey,
    queryFn: async () => {
      try {
        return await api.getProjectChannel(project.id, { workspaceId: ws });
      } catch (error) {
        // Drop cached history on revoked access, even if the next poll times out.
        if (error instanceof ApiError && [401, 403, 404].includes(error.status)) return null;
        throw error;
      }
    },
    enabled: visible && !room,
    refetchInterval: visible && !room ? 2500 : false,
    retry: false,
    gcTime: 0,
  });
  useSuppressChatFab(visible);
  const messages = channel.data?.messages ?? [];
  const lead = agents.find((a) => a.id === channel.data?.lead);
  const canCall = !!lead && channel.data?.can_call;
  const roots = messages.filter((x) => x.root === x.id);
  const byId = new Map(messages.map((x) => [x.id, x]));
  const groups = new Map<string, Message[]>();
  for (const m of messages) {
    if (m.id !== m.root) {
      const g = groups.get(m.root) ?? [];
      g.push(m);
      groups.set(m.root, g);
    }
  }
  const root = byId.get(thread);
  const replies = groups.get(thread) ?? [];
  const following = (m: Message) =>
    m.following ??
    (m.author === me || groups.get(m.root)?.some((x) => x.author === me));
  const fresh = (m: Message) =>
    following(m) &&
    !!groups
      .get(m.root)
      ?.some((x) => x.author !== me && (!m.seen || x.at > m.seen));
  const threads = roots
    .filter(
      (m) =>
        groups.has(m.id) &&
        (!mine || following(m)) &&
        (!unread || fresh(m)) &&
        [m, ...(groups.get(m.id) ?? [])].some((x) =>
          x.body.toLocaleLowerCase().includes(find.toLocaleLowerCase()),
        ),
    )
    .sort((a, b) =>
      (groups.get(b.id)?.at(-1)?.at ?? "").localeCompare(
        groups.get(a.id)?.at(-1)?.at ?? "",
      ),
    );
  const rows = thread
    ? replies
    : messages.filter((x) => x.id === x.root || x.broadcast);
  const d = drafts[thread] ?? { body: "" };
  function edit(change: Partial<Draft>) {
    save((prev) => ({
      ...prev,
      [thread]: {
        ...d,
        visibility: d.visibility ?? channel.data?.visibility,
        ...change,
        request: undefined,
      },
    }));
  }
  function move(id = "", anchor = "") {
    if (feed.current) positions.current.set(thread, feed.current.scrollTop);
    target.current = anchor;
    chat(null);
    list(false);
    setThread(id);
    setNewest(false);
  }
  const action = useMutation({
    mutationFn: (input: Parameters<typeof api.postProjectChannel>[1]) =>
      api.postProjectChannel(project.id, input, { workspaceId: ws }),
    onSuccess: () => qc.invalidateQueries({ queryKey }),
    onError: () => {
      toast.error(label("error"));
      void qc.invalidateQueries({ queryKey });
    },
  });
  const create = useMutation({
    mutationFn: (agent_id: string) =>
      api.createChatSession(
        { agent_id, project_id: project.id },
        { workspaceId: ws },
      ),
    onSuccess: (session) => {
      if (!session.id) return;
      void qc.invalidateQueries({ queryKey: options.queryKey });
      enter(session);
    },
    onError: () => toast.error(label("error")),
  });
  function enter(session: ChatSession) {
    const seed = choosing?.excerpt;
    chat({
      session,
      seed: seed ? "> " + seed.replaceAll("\n", "\n> ") + "\n\n" : undefined,
      origin: choosing?.quote?.root,
    });
    pick(null);
  }
  const lastId = rows.at(-1)?.id;
  const loaded = !!channel.data;
  const location = useRef<string | null>(null);
  useEffect(() => {
    const el = feed.current;
    if (!el || !loaded || room || listing) {
      location.current = null;
      return;
    }
    const anchor = target.current;
    target.current = "";
    const node = Array.from(
      el.querySelectorAll<HTMLElement>("[data-message]"),
    ).find((n) => n.dataset.message === anchor);
    if (node) node.scrollIntoView({ block: "center" });
    else if (anchor === "end") el.scrollTop = el.scrollHeight;
    else if (location.current !== thread)
      el.scrollTop =
        positions.current.get(thread) ?? (thread ? 0 : el.scrollHeight);
    else if (el.scrollHeight - el.scrollTop - el.clientHeight < 170)
      el.scrollTop = el.scrollHeight;
    else setNewest(true);
    location.current = thread;
  }, [thread, loaded, lastId, listing, room]);
  const seen =
    !!thread &&
    !!lastId &&
    !!root &&
    (!root.seen || (!!rows.at(-1) && root.seen < rows.at(-1)!.at));
  useEffect(() => {
    if (
      visible &&
      !room &&
      !listing &&
      seen &&
      !newest &&
      document.visibilityState === "visible"
    ) {
      void api
        .postProjectChannel(
          project.id,
          { root: thread, read: true },
          { workspaceId: ws },
        )
        .then(() =>
          qc.invalidateQueries({
            queryKey: ["project-channel", ws, project.id, me],
          }),
        )
        .catch(() => {});
    }
  }, [
    thread,
    seen,
    lastId,
    listing,
    visible,
    newest,
    room,
    project.id,
    ws,
    me,
    qc,
  ]);
  function extract(m: Message) {
    const text = window.getSelection()?.toString().trim();
    return text && m.body.includes(text) ? text : m.body;
  }
  function quote(m: Message) {
    const excerpt = extract(m);
    const auto = m.agent && m.author === lead?.id && canCall;
    save((prev) => ({
      ...prev,
      [m.root]: {
        ...(prev[m.root] ?? { body: "" }),
        quote: m,
        excerpt,
        lead: auto ? m.author : undefined,
        supplement: undefined,
        visibility: prev[m.root]?.visibility ?? channel.data?.visibility,
        request: undefined,
      },
    }));
    move(m.root, "end");
    requestAnimationFrame(() => box.current?.focus());
  }
  const recipient = d.lead ?? d.mentionedLead?.id;
  const stale = recipient && recipient !== channel.data?.lead;
  const audience = d.visibility && d.visibility !== channel.data?.visibility;
  async function send() {
    if (!d.body.trim() || action.isPending || stale || audience || (recipient && !canCall)) return;
    const request = d.request ?? crypto.randomUUID();
    save((prev) => ({ ...prev, [thread]: { ...d, request } }));
    try {
      await action.mutateAsync({
        request,
        body: d.body,
        root: thread || undefined,
        reply: d.quote?.id,
        excerpt: d.excerpt,
        broadcast: !!thread && d.broadcast,
        lead: recipient,
        supplement: d.supplement,
        visibility: channel.data?.visibility,
      });
      save((prev) => ({ ...prev, [thread]: { body: "" } }));
      if (d.broadcast) {
        const updated = qc.getQueryData<typeof channel.data>(queryKey);
        move(
          "",
          updated?.messages.find((m) => m.request === request)?.id ?? "end",
        );
      } else if (feed.current)
        feed.current.scrollTop = feed.current.scrollHeight;
    } catch {
      /* Keep the draft and request id for a safe retry. */
    }
  }
  function icon(m: Message) {
    return (
      <ActorAvatar
        actorType={m.agent ? "agent" : "member"}
        actorId={m.author}
        size="md"
      />
    );
  }
  function run(m: Message) {
    const running = live.has(m.status);
    if (!m.task) return null;
    const task = m.task;
    return (
      <div className="mt-2">
        <div className={meta}>
          {running ? (
            <span className="size-1.5 animate-pulse rounded-full bg-brand motion-reduce:animate-none" />
          ) : (
            <Check className="size-3" />
          )}
          <span className="truncate">{m.executor}</span>
          <span>
            {m.status === "queued"
              ? label("queued")
              : running
                ? label("working")
                : m.status === "completed"
                  ? label("finished")
                  : label("stopped")}
          </span>
          {running && m.author === me && (
            <div className="ml-auto flex">
              {m.can_supplement && lead && canCall && (
                <Button
                  variant="ghost"
                  size="xs"
                  onClick={() => {
                    save((prev) => ({
                      ...prev,
                      [m.root]: {
                        ...(prev[m.root] ?? { body: "" }),
                        supplement: task,
                        lead: lead.id,
                      },
                    }));
                    move(m.root, "end");
                    requestAnimationFrame(() => box.current?.focus());
                  }}
                >
                  <Plus />
                  {label("add")}
                </Button>
              )}
              <Button
                size="xs"
                variant="ghost"
                disabled={action.isPending}
                onClick={() => action.mutate({ stop: task })}
              >
                {label("stop")}
              </Button>
            </div>
          )}
        </div>
        {!!m.steps.length && (
          <details
            open={running}
            className="mt-1 text-caption text-muted-foreground"
          >
            <summary className="cursor-pointer">
              {label("steps")} · {m.steps.length}
            </summary>
            <div className="ml-1 mt-1 space-y-1 border-l pl-3">
              {m.steps
                .slice()
                .reverse()
                .map((step, i) => (
                  <div key={i}>
                    {label(
                      step === "read" ||
                        step === "search" ||
                        step === "command" ||
                        step === "edit"
                        ? step
                        : "tool",
                    )}
                  </div>
                ))}
            </div>
          </details>
        )}
      </div>
    );
  }
  // A quiet check-in can still have a conversation attached to it.
  function topicText(m: Message) {
    return m.body || (m.agent && m.id === m.root && !live.has(m.status) && (!m.status || m.status === "completed")
      ? t(($) => $.wakeup.outcomes.checked_in_silent)
      : "");
  }
  function row(m: Message) {
    const group = groups.get(m.root) ?? [],
      last = group.at(-1);
    const busy = [m, ...group].find((x) => live.has(x.status));
    const source = m.reply ? byId.get(m.reply) : null;
    return (
      <article
        data-message={m.id}
        key={m.id}
        className="group relative flex min-w-0 items-start gap-2 rounded-lg px-2 py-2 hover:bg-muted/60"
      >
        {icon(m)}
        <div className="min-w-0 flex-1">
          <div className="mb-1 flex items-center gap-2 text-label font-semibold">
            {m.name}
            {m.author === lead?.id && (
              <span className="text-caption font-normal text-muted-foreground">
                {label("lead")}
              </span>
            )}
            <time className="text-micro font-normal tabular-nums text-muted-foreground">
              {new Date(m.at).toLocaleTimeString([], {
                hour: "2-digit",
                minute: "2-digit",
              })}
            </time>
          </div>
          {!thread && m.broadcast && (
            <button
              className={meta + " mb-2 hover:text-brand"}
              onClick={() => move(m.root, m.id)}
            >
              <MessagesSquare className="size-3.5" />
              {label("from")} · {group.length}
              <ChevronRight className="size-3" />
            </button>
          )}
          {source && (m.excerpt || m.agent) && (
            <button
              className="mb-1 line-clamp-2 border-l-2 pl-2 text-left text-caption text-muted-foreground [overflow-wrap:anywhere]"
              onClick={() => {
                if (thread)
                  document
                    .getElementById("channel-" + source.id)
                    ?.scrollIntoView({ block: "center" });
                else move(m.root, source.id);
              }}
            >
              {source.name} · {m.excerpt || source.body}
            </button>
          )}
          <div
            id={"channel-" + m.id}
            className="text-body leading-relaxed [overflow-wrap:anywhere]"
          >
            {m.agent ? (
              <RichContent content={topicText(m)} density="compact" phase="settled" />
            ) : (
              <span className="whitespace-pre-wrap">{m.body}</span>
            )}
          </div>
          {thread || (m.agent && !m.body && !last) ? (
            run(m)
          ) : m.id === m.root && (last || (!m.agent && m.task)) ? (
            <button
              onClick={() => move(m.id, "end")}
              className={
                meta + " mt-2 w-full min-w-0 text-left hover:text-foreground"
              }
            >
              <MessagesSquare className="size-3.5 shrink-0 text-brand" />
              <span className="shrink-0 font-medium text-brand">
                {group.length}{" "}
                {label(group.length === 1 ? "single" : "replies")}
              </span>
              {fresh(m) && (
                <i className="size-1.5 shrink-0 rounded-full bg-brand" />
              )}
              <span className="truncate">
                {busy
                  ? busy.executor +
                    " · " +
                    label(busy.status === "queued" ? "queued" : "working")
                  : last
                    ? last.name + " · " + (last.body.replace(/\[([^\]]+)\]\(mention:\/\/issue\/[^)]+\)/g, "$1") || label("stopped"))
                    : m.executor +
                      " · " +
                      label(m.status === "completed" ? "finished" : "stopped")}
              </span>
              <ChevronRight className="size-3 shrink-0" />
            </button>
          ) : null}
          {!project.archived_at && (
            <div className="mt-1 flex gap-0.5 text-muted-foreground @min-[500px]:absolute @min-[500px]:-top-3 @min-[500px]:right-2 @min-[500px]:mt-0 @min-[500px]:rounded-lg @min-[500px]:border @min-[500px]:bg-surface @min-[500px]:shadow-surface [@media(hover:hover)]:opacity-0 group-focus-within:opacity-100 group-hover:opacity-100">
              <Button
                variant="ghost"
                size="xs"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => quote(m)}
              >
                <CornerUpLeft />
                {label("reply")}
              </Button>
              <Button
                variant="ghost"
                size="xs"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() =>
                  pick({ quote: m, body: "", excerpt: extract(m) })
                }
              >
                <Lock />
                {label("ask")}
              </Button>
            </div>
          )}
        </div>
      </article>
    );
  }

  const back = (
    <Button variant="ghost" size="sm" onClick={() => move()}>
      <ArrowLeft />
      {label("main")}
    </Button>
  );
  if (room === "legacy")
    return (
      <div className="flex h-full flex-col">
        <div className={meta + " border-b px-2 py-1"}>
          {back}
          <Lock className="size-3" />
          {label("old")}
        </div>
        <div className="min-h-0 flex-1">{legacy}</div>
      </div>
    );
  const privateRooms = sessions.filter(
    (s) =>
      s.project_id === project.id &&
      s.status === "active" &&
      !s.is_project_main,
  );
  const current = room && agents.find((a) => a.id === room.session.agent_id);
  const locked = !!project.archived_at || action.isPending;
  return (
    <section
      data-testid="project-channel"
      className="@container flex h-full min-h-0 min-w-0 flex-col bg-page-canvas"
    >
      <header className="flex h-12 shrink-0 items-center gap-1 border-b px-2 text-label font-medium">
        <CollapsedNavTrigger />
        {thread || listing || room ? (
          back
        ) : (
          <>
            <span className="hidden max-w-32 truncate @min-[580px]:block">
              {project.title}
            </span>
            <Hash className="size-4" />
            {label("main")}
          </>
        )}
        {room ? (
          <span className={meta + " min-w-0"}>
            <Lock className="size-4" />
            <span className="truncate">{current?.name}</span>
          </span>
        ) : thread && !listing ? (
          <Button
            size="xs"
            variant="ghost"
            onClick={() =>
              action.mutate({ root: thread, follow: !root || !following(root) })
            }
          >
            <Bell />
            {root && following(root) ? label("following") : label("follow")}
          </Button>
        ) : (
          <Button variant="ghost" size="xs" aria-label={label("threads")} onClick={() => list(!listing)}>
            <MessagesSquare />
            <span className="hidden @min-[540px]:inline">{label("threads")}</span>
            {roots.some(fresh) && (
              <span className="size-1.5 rounded-full bg-brand" />
            )}
          </Button>
        )}
        {!thread && !listing && (
          <Button
            size="xs"
            variant="ghost"
            className="text-muted-foreground"
            onClick={() => pick({ body: "" })}
          >
            <Lock />
            {label("private")}
            <ChevronDown />
          </Button>
        )}
        <div className="flex-1" />
        {!room && canCall && (
          <ChannelCheckin key={project.channel_checkin ? project.id : project.chat_session_id} project={project} owner={owner} />
        )}
        {!room && (
          <div className="shrink-0">
            <ProjectWorkbenchLeadPicker
              leadAgentId={project.lead_agent_id}
              variant={project.lead_agent_id ? "swap" : "activate"}
              projectTitle={project.title}
              issueCount={project.issue_count}
              beforeCreateAgent={() => qc.setQueryData(draftKey, { thread, drafts })}
              onSelect={project.lead_agent_id ? confirmSwap : onSwapLeadAgent}
              disabled={swappingLead || !!project.archived_at}
            />
          </div>
        )}
        {menu && (
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  size="icon-xs"
                  aria-label={t(($) => $.page.row_menu)}
                  variant="ghost"
                />
              }
            >
              <MoreHorizontal />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">{menu}</DropdownMenuContent>
          </DropdownMenu>
        )}
        <Button
          size="icon-sm"
          ref={toggleRef}
          variant="ghost"
          aria-label={t(($) => $.detail.sidebar_tooltip)}
          onClick={onToggleRightPanel}
        >
          <PanelRight />
        </Button>
      </header>
      {room ? (
        <PrivateChat
          key={room.session.id}
          visible={visible}
          room={room}
          share={publish}
        />
      ) : !channel.data?.visibility ? (
        <div className="m-auto text-label text-muted-foreground">
          {channel.isLoading ? (
            label("loading")
          ) : (
            <Button variant="ghost" onClick={() => void channel.refetch()}>
              {label("retry")}
            </Button>
          )}
        </div>
      ) : listing ? (
        <div className="min-h-0 flex-1 overflow-auto p-4">
          <Input
            placeholder={label("search")}
            value={find}
            onChange={(e) => search(e.target.value)}
          />
          <div className="my-3 flex items-center gap-2">
            <Button
              variant={mine ? "secondary" : "ghost"}
              size="xs"
              onClick={() => filter(!mine)}
            >
              {label("following")}
            </Button>
            <Button
              variant={unread ? "secondary" : "ghost"}
              size="xs"
              onClick={() => only(!unread)}
            >
              {label("unread")}
            </Button>
          </div>
          {threads.map((m) => (
            <button
              className="flex w-full gap-2 border-t py-3 text-left hover:bg-muted"
              key={m.id}
              onClick={() =>
                move(
                  m.id,
                  groups.get(m.id)?.find((x) => !m.seen || x.at > m.seen)?.id ??
                    "end",
                )
              }
            >
              {icon(m)}
              <div className="min-w-0 flex-1">
                <div className={meta}>
                  {m.name}
                  {following(m) && <Bell className="size-3" />}
                  {fresh(m) && (
                    <span className="size-1.5 rounded-full bg-brand" />
                  )}
                  <span className="ml-auto">
                    {groups.get(m.id)?.length} {label(groups.get(m.id)?.length === 1 ? "single" : "replies")}
                  </span>
                </div>
                <div className="truncate text-body">{topicText(m)}</div>
                <div className="truncate text-caption text-muted-foreground">
                  {groups.get(m.id)?.at(-1)?.body}
                </div>
              </div>
            </button>
          ))}
          {!threads.length && (
            <p className="py-4 text-label text-muted-foreground">
              {label("none")}
            </p>
          )}
        </div>
      ) : (
        <>
          <div
            ref={feed}
            className="min-h-0 flex-1 overflow-auto px-2 py-4 @min-[520px]:px-4"
            onScroll={(e) => {
              const el = e.currentTarget;
              if (el.scrollHeight - el.scrollTop - el.clientHeight < 40)
                setNewest(false);
            }}
          >
            {root && (
              <>
                {row(root)}
                <div className={meta + " mx-2 my-3"}>
                  {replies.length}{" "}
                  {label(replies.length === 1 ? "single" : "replies")}
                  <div className="flex-1 border-t" />
                </div>
              </>
            )}
            <div className="space-y-2">{rows.map(row)}</div>
            {!rows.length && !root && (
              <div className="flex h-full flex-col items-center justify-center gap-2 text-muted-foreground">
                <Hash className="size-6" />
                <h2 className="text-title-sm font-medium text-foreground">
                  {project.title}
                </h2>
                <p className="max-w-xs text-center text-label">
                  {label(lead ? "intro" : "humans")}
                </p>
              </div>
            )}
          </div>
          {newest && (
            <Button
              size="xs"
              className="mx-auto"
              variant="outline"
              onClick={() => {
                if (feed.current)
                  feed.current.scrollTop = feed.current.scrollHeight;
                setNewest(false);
              }}
            >
              {label("latest")}
            </Button>
          )}
          {!thread && (
            <ProjectRunningAgentsPill
              projectId={project.id}
              visible={visible}
            />
          )}
          {!project.archived_at && (
            <div className="mx-3 mb-3 mt-2 shrink-0 rounded-xl border bg-surface p-2 shadow-surface focus-within:border-foreground/30">
              {d.quote && (
                <div className={meta + " mb-1 border-l-2 border-brand px-2"}>
                  <span className="truncate">
                    {d.quote.name} · {d.excerpt}
                  </span>
                  <Button
                    size="icon-xs"
                    variant="ghost"
                    className="ml-auto"
                    aria-label={label("clear")}
                    onClick={() =>
                      edit({
                        quote: undefined,
                        excerpt: undefined,
                        lead: d.quote?.agent ? undefined : d.lead,
                      })
                    }
                  >
                    <X />
                  </Button>
                </div>
              )}
              {audience && (
                <Button
                  size="xs"
                  variant="outline"
                  onClick={() => edit({ visibility: channel.data?.visibility })}
                >
                  <AlertTriangle />
                  {label("audience")}
                </Button>
              )}
              <div className="flex items-start gap-1.5 px-1 py-1">
                {(d.lead || stale) && (
                  <Button
                    variant="secondary"
                    size="xs"
                    className="text-brand"
                    onClick={() =>
                      edit({
                        lead: undefined,
                        supplement: undefined,
                        mentionedLead: stale ? undefined : d.mentionedLead,
                      })
                    }
                  >
                    {stale
                      ? label("changed")
                      : d.supplement
                        ? label("add")
                        : "@" + lead?.name}
                    <X />
                  </Button>
                )}
                <Textarea
                  disabled={action.isPending}
                  placeholder={label(thread ? "reply" : "compose")}
                  rows={1}
                  value={d.body}
                  ref={box}
                  onChange={(e) => {
                    const body = e.target.value;
                    // Keep the original addressee while editing a stale draft.
                    const tag = d.mentionedLead && mentionsLead(body, d.mentionedLead.name)
                      ? d.mentionedLead
                      : lead && mentionsLead(body, lead.name)
                        ? { id: lead.id, name: lead.name }
                        : undefined;
                    edit({ body, mentionedLead: tag });
                  }}
                  onKeyDown={(e) => {
                    if (e.defaultPrevented || isImeComposing(e)) return;
                    if (!shortcutMatchesEvent(sendShortcut, e.nativeEvent)) return;
                    e.preventDefault();
                    if (!e.repeat) void send();
                  }}
                  className="max-h-36 min-h-9 resize-none border-0 bg-transparent p-0 text-body shadow-none focus-visible:ring-0 dark:bg-transparent"
                />
              </div>
              <div className={meta}>
                {canCall && lead ? (
                  <Button
                    size="xs"
                    variant="ghost"
                    title={lead.name}
                    onClick={() => {
                      edit({
                        lead: d.lead ? undefined : lead.id,
                        supplement: undefined,
                      });
                      box.current?.focus();
                    }}
                  >
                    <AtSign />
                    <span className="hidden max-w-24 truncate @min-[480px]:block">
                      {lead.name}
                    </span>
                  </Button>
                ) : lead ? (
                  <span className="truncate">{label("noCall")}</span>
                ) : null}
                <div className="flex-1" />
                {thread ? (
                  <label className={meta}>
                    <Checkbox
                      checked={!!d.broadcast}
                      onCheckedChange={(v) => edit({ broadcast: v })}
                    />
                    {label("sync")}
                  </label>
                ) : (
                  <span className={meta}>
                    <Users className="size-3" />
                    {label(
                      channel.data.visibility === "private"
                        ? "project"
                        : "workspace",
                    )}
                  </span>
                )}
                <Button
                  size="icon-sm"
                  // eslint-disable-next-line no-restricted-syntax -- composer send button
                  className="rounded-full"
                  aria-label={label("send")}
                  disabled={
                    locked ||
                    !d.body.trim() ||
                    !!stale ||
                    !!audience ||
                    !!(recipient && !canCall)
                  }
                  onClick={() => void send()}
                >
                  <ArrowUp />
                </Button>
              </div>
            </div>
          )}
        </>
      )}
      <Dialog
        open={!!choosing}
        onOpenChange={(v) => {
          if (!v) pick(null);
        }}
      >
        <DialogContent className="max-h-[85%] overflow-auto">
          <DialogHeader>
            <DialogTitle>{label("private")}</DialogTitle>
            <DialogDescription>{label("onlyMe")}</DialogDescription>
          </DialogHeader>
          {choosing?.excerpt && (
            <p className="line-clamp-3 border-l-2 pl-2 text-label text-muted-foreground">
              {choosing.excerpt}
            </p>
          )}
          <div className="space-y-1">
            {owner && (
              <Button
                variant="ghost"
                className="w-full justify-start"
                onClick={() => {
                  pick(null);
                  chat("legacy");
                }}
              >
                <Lock />
                {label("old")}
              </Button>
            )}
            {privateRooms.map((s) => (
              <Button
                key={s.id}
                className="w-full justify-start"
                variant="ghost"
                onClick={() => enter(s)}
              >
                <ActorAvatar actorType="agent" actorId={s.agent_id} size="sm" />
                <span className="truncate">
                  {agents.find((a) => a.id === s.agent_id)?.name} ·{" "}
                  {s.title ||
                    s.last_message?.content ||
                    new Date(s.created_at).toLocaleString()}
                </span>
              </Button>
            ))}
          </div>
          <div className={meta}>{label("new")}</div>
          <div>
            {agents
              .filter((a) => !a.archived_at)
              .map((a) => (
                <Button
                  disabled={create.isPending}
                  key={a.id}
                  className="w-full justify-start"
                  variant="ghost"
                  onClick={() => create.mutate(a.id)}
                >
                  <ActorAvatar actorType="agent" actorId={a.id} size="sm" />
                  {a.name}
                  <Plus className="ml-auto" />
                </Button>
              ))}
          </div>
        </DialogContent>
      </Dialog>
      <Dialog
        open={share !== null}
        onOpenChange={(v) => {
          if (!v) publish(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{label("share")}</DialogTitle>
            <DialogDescription>
              {label("preview")} ·{" "}
              {label(
                project.visibility === "private" ? "project" : "workspace",
              )}
            </DialogDescription>
          </DialogHeader>
          <Textarea
            value={share ?? ""}
            onChange={(e) => publish(e.target.value)}
          />
          <DialogFooter>
            <Button
              disabled={action.isPending || !share?.trim()}
              onClick={() => {
                if (!room) return;
                const origin = room.origin;
                action.mutate(
                  {
                    body: share?.trim(),
                    request: crypto.randomUUID(),
                    root: origin,
                    visibility: project.visibility ?? "workspace",
                  },
                  {
                    onSuccess: () => {
                      publish(null);
                      move(origin, "end");
                    },
                  },
                );
              }}
            >
              {label("send")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog
        open={!!swap}
        onOpenChange={(v) => {
          if (!v) confirmSwap("");
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {lead?.name} → {agents.find((a) => a.id === swap)?.name}
            </DialogTitle>
            <DialogDescription>{label("handoff")}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              onClick={() => {
                onSwapLeadAgent(swap);
                confirmSwap("");
              }}
            >
              {label("switch")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}
