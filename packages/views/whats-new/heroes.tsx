"use client";

import { useState, type CSSProperties, type ReactNode } from "react";
import { QRCode } from "react-qr-code";
import { inboxSnoozeOptions } from "@multica/core/inbox/snooze";
import { createShortcutChord } from "@multica/core/shortcuts";
import {
  AlarmClock,
  AppWindow,
  Archive,
  ArrowLeft,
  ArrowUp,
  Bot,
  CalendarDays,
  Check,
  ChevronDown,
  ChevronRight,
  CircleCheck,
  CircleDot,
  Clock,
  Copy,
  Ellipsis,
  FileText,
  Flag,
  Folder,
  FolderKanban,
  FolderOpen,
  GripVertical,
  Info,
  KeyRound,
  Laptop,
  Lightbulb,
  MessageSquare,
  Paperclip,
  Pin,
  Plus,
  Quote,
  RotateCw,
  ScrollText,
  Search,
  Server,
  Settings2,
  Smartphone,
  Square,
  Trash2,
  Users,
  WeChat,
} from "@multica/ui/icons";
import { BellToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { Kbd } from "@multica/ui/components/ui/kbd";
import { cn } from "@multica/ui/lib/utils";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { SkillIcon } from "../skills/lib/skill-icon";
import { useLocale, useT } from "../i18n";
import { formatSnoozeTime } from "../inbox/components/inbox-snooze-time";
import { useSnoozeChoices } from "../inbox/components/use-snooze-choices";
import { StatusIcon } from "../issues/components/status-icon";
import { ProjectIcon } from "../projects/components/project-icon";

/**
 * Hero art for the What's new deck: a small mock of the feature built from
 * the product's own tokens and strings, so it follows the theme and locale.
 * The ground is a fixed color, picked per highlight for variety; each one
 * reads against both the light and the dark card.
 */
export type HeroGround = "brand" | "orange" | "lime" | "ice";

export interface WhatsNewHero {
  ground: HeroGround;
  Art: () => ReactNode;
}

const GROUNDS: Record<HeroGround, { color: string; dots: string }> = {
  brand: { color: "var(--brand)", dots: "rgb(255 255 255 / 0.22)" },
  orange: { color: "#ff6a2b", dots: "rgb(17 18 22 / 0.16)" },
  lime: { color: "#d9f45e", dots: "rgb(17 18 22 / 0.14)" },
  ice: { color: "#c9d7ff", dots: "rgb(17 18 22 / 0.12)" },
};

export function HeroFrame({ hero }: { hero: WhatsNewHero }) {
  const ground = GROUNDS[hero.ground];
  const style: CSSProperties = {
    backgroundColor: ground.color,
    backgroundImage: `radial-gradient(${ground.dots} 1px, transparent 1.4px)`,
    backgroundSize: "14px 14px",
  };
  const { Art } = hero;
  return (
    <div aria-hidden="true" inert className="relative h-44 overflow-hidden select-none" style={style}>
      <Art />
    </div>
  );
}

/** A cropped product surface; it bleeds off the right and bottom edges. */
function Surface({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div
      className={cn(
        "absolute overflow-hidden rounded-lg bg-surface-raised text-popover-foreground shadow-floating ring-1 ring-black/5 dark:ring-white/10",
        className,
      )}
    >
      {children}
    </div>
  );
}

function Menu({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div
      className={cn(
        "absolute z-10 rounded-lg bg-popover p-1 text-popover-foreground shadow-menu ring-1 ring-black/5 dark:ring-white/10",
        className,
      )}
    >
      {children}
    </div>
  );
}

function MenuItem({
  icon,
  active,
  danger,
  children,
}: {
  icon: ReactNode;
  active?: boolean;
  danger?: boolean;
  children: ReactNode;
}) {
  return (
    <div
      className={cn(
        "flex h-7 items-center gap-2 rounded-md px-2 text-label whitespace-nowrap [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-muted-foreground",
        active && "bg-accent",
        danger && "text-destructive [&_svg]:text-destructive",
      )}
    >
      {icon}
      {children}
    </div>
  );
}

/** Names in the art: proper nouns that read the same in every locale. */
const SAMPLE = {
  author: "Multica",
  machine: "MacBook Pro",
  webApp: "Web app",
  desktopApp: "Desktop app",
  agent: "Builder",
  lead: "Lead Agent",
  mcpUrl: "https://api.multica.ai/w/acme/mcp",
};

/* ── Community themes: the theme store ─────────────────────────────── */

interface ThemeSample {
  name: string;
  version: string;
  paper: string;
  panel: string;
  ink: string;
  accent: string;
  inUse?: boolean;
}

const THEME_SAMPLES: ThemeSample[] = [
  { name: "Linen", version: "1.1.0", paper: "#f7f1e6", panel: "#ece3d2", ink: "#5a4632", accent: "#a0522d" },
  { name: "Flexoki", version: "1.0.0", paper: "#fffcf0", panel: "#f2f0e5", ink: "#100f0f", accent: "#205ea6", inUse: true },
  { name: "MS-DOS", version: "1.2.0", paper: "#0000aa", panel: "#000080", ink: "#ffffff", accent: "#55ffff" },
];

function ThemeThumb({ theme }: { theme: ThemeSample }) {
  return (
    <div className="flex h-12 gap-1.5 p-2" style={{ backgroundColor: theme.paper }}>
      <div className="flex w-1/4 flex-col gap-1 rounded-xs p-1" style={{ backgroundColor: theme.panel }}>
        {[70, 90, 55].map((w) => (
          <span key={w} className="h-1 rounded-full" style={{ width: `${w}%`, backgroundColor: theme.ink, opacity: 0.35 }} />
        ))}
      </div>
      <div className="flex flex-1 flex-col gap-1 pt-0.5">
        <span className="h-1.5 w-3/5 rounded-full" style={{ backgroundColor: theme.ink, opacity: 0.8 }} />
        {[92, 80, 86].map((w) => (
          <span key={w} className="h-1 rounded-full" style={{ width: `${w}%`, backgroundColor: theme.ink, opacity: 0.25 }} />
        ))}
        <span className="mt-auto h-2.5 w-8 rounded-xs" style={{ backgroundColor: theme.accent }} />
      </div>
    </div>
  );
}

function ThemesArt() {
  const { t } = useT("settings");
  return (
    <Surface className="top-4 left-6 w-[30rem]">
      <div className="flex items-center gap-2 px-4 pt-3">
        <span className="text-body font-semibold">{t(($) => $.appearance.store.title)}</span>
        <span className="rounded-sm bg-muted px-1.5 text-micro font-medium text-muted-foreground">
          {t(($) => $.appearance.import.beta)}
        </span>
        <div className="ml-3 flex h-7 w-44 items-center gap-1.5 rounded-md px-2 text-caption text-muted-foreground ring-1 ring-border">
          <Search className="size-3.5 shrink-0" />
          <span className="truncate">{t(($) => $.appearance.store.search)}</span>
        </div>
      </div>
      <div className="grid grid-cols-3 gap-2 p-4 pt-3">
        {THEME_SAMPLES.map((theme) => (
          <div key={theme.name} className="overflow-hidden rounded-lg ring-1 ring-border">
            <ThemeThumb theme={theme} />
            <div className="px-2.5 py-2">
              <div className="flex items-baseline gap-1.5">
                <span className="text-label font-medium">{theme.name}</span>
                <span className="text-micro text-muted-foreground tabular-nums">{theme.version}</span>
              </div>
              <div className="mt-1.5 flex items-center justify-between gap-2">
                <span className="truncate text-micro text-muted-foreground">
                  {t(($) => $.appearance.store.by, { author: SAMPLE.author })}
                </span>
                {theme.inUse ? (
                  <span className="inline-flex h-5 shrink-0 items-center gap-1 rounded-md bg-muted px-1.5 text-micro font-medium text-muted-foreground">
                    <Check className="size-3" />
                    {t(($) => $.appearance.store.in_use)}
                  </span>
                ) : (
                  <span className="inline-flex h-5 shrink-0 items-center rounded-md bg-primary px-1.5 text-micro font-medium text-primary-foreground">
                    {t(($) => $.appearance.store.install)}
                  </span>
                )}
              </div>
            </div>
          </div>
        ))}
      </div>
    </Surface>
  );
}

/* ── Environment controls: the issue sidebar section ───────────────── */

function EnvRow({ icon, name, meta, active }: { icon: ReactNode; name: string; meta: string; active?: boolean }) {
  const { t } = useT("issues");
  return (
    <div className={cn("relative flex items-start gap-2 rounded-md px-2 py-2", active && "bg-accent/60")}>
      <span className="mt-px text-success [&_svg]:size-3.5">{icon}</span>
      <div className="min-w-0 flex-1">
        <p className="flex items-center gap-2">
          <span className="min-w-0 flex-1 truncate text-label font-medium">{name}</span>
          {active ? (
            <span className="grid size-5 place-items-center rounded-md bg-surface-raised text-muted-foreground shadow-surface ring-1 ring-border">
              <Ellipsis className="size-3.5" />
            </span>
          ) : (
            <span className="inline-flex shrink-0 items-center gap-1 text-caption text-success">
              <span className="size-1.5 rounded-full bg-success" />
              {t(($) => $.environments.state.running)}
            </span>
          )}
        </p>
        <p className="mt-1 truncate text-caption text-muted-foreground tabular-nums">{meta}</p>
      </div>
    </div>
  );
}

function EnvironmentsArt() {
  const { t } = useT("issues");
  const expires = t(($) => $.environments.expires_in_hours, { count: 23 });
  return (
    <>
      <Surface className="top-5 left-6 w-[19rem]">
        <div className="flex h-9 items-center gap-1 px-3">
          <span className="text-label font-medium">{t(($) => $.environments.section_title)}</span>
          <ChevronDown className="size-3 text-muted-foreground" />
          <span className="ml-auto text-caption text-muted-foreground">
            {t(($) => $.environments.running_count, { count: 2 })}
          </span>
          <Plus className="ml-1.5 size-3.5 text-muted-foreground" />
        </div>
        <div className="px-1 pb-2">
          <div className="flex min-h-7 items-center gap-1.5 px-2 text-micro text-muted-foreground">
            <Laptop className="size-3 shrink-0" />
            <span>{SAMPLE.machine}</span>
            <span className="rounded-xs bg-muted px-1 font-medium">{t(($) => $.environments.this_machine)}</span>
          </div>
          <EnvRow icon={<AppWindow />} name={SAMPLE.desktopApp} meta={expires} active />
          <EnvRow icon={<Server />} name={SAMPLE.webApp} meta={`localhost:3000 · ${expires}`} />
        </div>
      </Surface>
      <Menu className="top-[7.25rem] left-[8.75rem] w-44">
        <MenuItem icon={<AppWindow />} active>
          {t(($) => $.environments.focus)}
        </MenuItem>
        <MenuItem icon={<ScrollText />}>{t(($) => $.environments.view_logs)}</MenuItem>
        <MenuItem icon={<RotateCw />}>{t(($) => $.environments.restart)}</MenuItem>
        <MenuItem icon={<Square />}>{t(($) => $.environments.stop_confirm_item)}</MenuItem>
      </Menu>
    </>
  );
}

/* ── Chat annotations: a selected passage and its note ─────────────── */

function TextLine({ words, selected }: { words: number[]; selected?: [number, number] }) {
  return (
    <div className="flex h-5 items-center">
      {words.map((w, i) => {
        const inSelection = selected && i >= selected[0] && i <= selected[1];
        return (
          <span
            key={i}
            className={cn("flex h-5 items-center px-[3px]", inSelection && "bg-brand/20")}
          >
            <span
              className={cn("h-1.5 rounded-full", inSelection ? "bg-foreground/55" : "bg-muted-foreground/30")}
              style={{ width: w }}
            />
          </span>
        );
      })}
    </div>
  );
}

function AnnotationsArt() {
  const { t } = useT("issues");
  return (
    <>
      <Surface className="top-5 left-6 w-[22rem]">
        <div className="px-4 pt-3">
          <div className="flex items-center gap-2">
            <span className="grid size-5 place-items-center rounded-full bg-brand/10 text-brand">
              <Bot className="size-3" />
            </span>
            <span className="text-label font-medium">{SAMPLE.agent}</span>
          </div>
          <div className="mt-2 pl-7">
            <TextLine words={[34, 52, 22, 40, 60, 28]} selected={[1, 3]} />
            <TextLine words={[44, 30, 58, 36, 26, 48]} />
            <TextLine words={[50, 38, 24, 46]} />
          </div>
        </div>
        <div className="mx-3 mt-3 mb-3 flex items-center gap-2 rounded-lg px-2 py-1.5 ring-1 ring-border">
          <span className="inline-flex h-5 items-center gap-1 rounded-md bg-muted px-1.5 text-micro font-medium text-muted-foreground">
            <Quote className="size-3" />
            {t(($) => $.reply.annotations.count, { count: 1 })}
          </span>
        </div>
      </Surface>
      <Menu className="top-[5.4rem] left-[6rem] flex w-60 items-center gap-2 py-1 pr-1 pl-3">
        <span className="min-w-0 flex-1 truncate text-label text-muted-foreground">
          {t(($) => $.reply.annotations.note_placeholder)}
        </span>
        <span className="inline-flex h-6 shrink-0 items-center rounded-md bg-primary px-2 text-caption font-medium text-primary-foreground">
          {t(($) => $.reply.annotations.confirm_add_short)}
        </span>
      </Menu>
    </>
  );
}

/* ── Inbox snooze: a Work panel Inbox row and its snooze menu ──────── */

function InboxRowArt({ title, detail, agent, active }: { title: number; detail: number; agent?: boolean; active?: boolean }) {
  return (
    <div className={cn("flex items-start gap-2 rounded-md px-2 py-1.5", active && "bg-accent/60")}>
      <span
        className={cn(
          "mt-0.5 grid size-5 shrink-0 place-items-center rounded-full",
          agent ? "bg-brand/10 text-brand" : "bg-muted",
        )}
      >
        {agent && <Bot className="size-3" />}
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-1.5 pt-1">
        <span className="h-1.5 rounded-full bg-foreground/55" style={{ width: title }} />
        <span className="h-1.5 rounded-full bg-muted-foreground/30" style={{ width: detail }} />
      </div>
      {active ? (
        <span className="flex shrink-0 gap-0.5 text-muted-foreground">
          <span className="grid size-5 place-items-center rounded-md bg-surface-selected text-foreground">
            <AlarmClock className="size-3" />
          </span>
          <span className="grid size-5 place-items-center rounded-md">
            <Archive className="size-3" />
          </span>
        </span>
      ) : (
        <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-brand" />
      )}
    </div>
  );
}

function SnoozeArt() {
  const { t } = useT("inbox");
  const { t: tLayout } = useT("layout");
  const locale = useLocale();
  const [now] = useState(() => new Date());
  // Keep this small illustration to four representative choices.
  const options = inboxSnoozeOptions(now).filter(({ preset }) =>
    preset === "hours_1" || preset === "hours_3" || preset === "tomorrow" || preset === "next_week",
  );
  const renderRow = (option: (typeof options)[number], active: boolean) => (
    <div
      key={option.preset}
      className={cn(
        "flex h-7 items-center gap-2 rounded-md px-2 text-label whitespace-nowrap",
        active && "bg-accent",
      )}
    >
      <span className="min-w-0 truncate">{t(($) => $.snooze[option.preset])}</span>
      <span className="ml-auto shrink-0 pl-2 text-caption whitespace-nowrap text-muted-foreground tabular-nums">
        {formatSnoozeTime(option.until, now, locale, { preferWeekday: true })}
      </span>
    </div>
  );
  return (
    <>
      <Surface className="top-4 left-6 w-[15rem]">
        <div className="flex h-8 items-center gap-1 px-3">
          <span className="text-label font-medium">{tLayout(($) => $.nav.inbox)}</span>
          <ChevronDown className="size-3 text-muted-foreground" />
          <span className="ml-auto text-caption text-muted-foreground tabular-nums">2</span>
        </div>
        <div className="px-1 pb-2">
          <InboxRowArt title={120} detail={88} agent active />
          <InboxRowArt title={96} detail={128} />
          <InboxRowArt title={136} detail={72} agent />
        </div>
      </Surface>
      <Menu className="top-[2.75rem] left-[8.75rem] w-56">
        <div className="px-2 py-1 text-caption font-medium text-muted-foreground">{t(($) => $.snooze.menu_title)}</div>
        {options.slice(0, 2).map((option, i) => renderRow(option, i === 0))}
        <div className="-mx-1 my-1 h-px bg-border" />
        {options.slice(2).map((option) => renderRow(option, false))}
      </Menu>
    </>
  );
}

/* ── Desktop voice input: hold the mic in a comment box and talk ───── */

/** A frozen take of the recorder's waveform; 0 is a silent dot. */
const VOICE_LEVELS = [0, 0, 0.3, 0.6, 0.9, 0.5, 0.75, 1, 0.65, 0.35, 0, 0.45, 0.8, 0.55, 0.95, 0.7, 0.4];

function VoiceArt() {
  const { t } = useT("editor");
  const { t: tIssues } = useT("issues");
  return (
    <div className="absolute top-[5.75rem] left-6 w-[20.5rem]">
      <div className="absolute bottom-full left-1/2 z-10 mb-3 flex h-10 -translate-x-1/2 items-center gap-2 whitespace-nowrap rounded-full bg-multica-ink px-4 text-multica-paper shadow-floating">
        <span className="size-2 shrink-0 rounded-full bg-[#ff5a52]" />
        <span className="flex h-5 items-center gap-[2px]">
          {VOICE_LEVELS.map((level, i) => (
            <span
              key={i}
              className={cn("w-[2.5px] rounded-full bg-current", level === 0 && "opacity-40")}
              style={{ height: level === 0 ? 2.5 : 2.5 + 17.5 * level }}
            />
          ))}
        </span>
        <span className="text-caption tabular-nums opacity-70">0:07</span>
        <span className="text-caption opacity-70">{t(($) => $.voice.release_to_insert)}</span>
      </div>
      <Surface className="relative">
        <div className="px-3 py-2 text-body text-muted-foreground">
          {tIssues(($) => $.comment.leave_comment_placeholder)}
        </div>
        <div className="flex h-9 items-center justify-end gap-1 px-2 pb-1 text-muted-foreground">
          <span className="grid size-7 place-items-center">
            <Paperclip className="size-4" />
          </span>
          <span className="grid size-7 place-items-center rounded-md bg-brand/10 text-brand">
            <span className="flex h-3.5 items-center gap-[2px]">
              {[0.7, 1, 0.8].map((h) => (
                <span key={h} className="w-[3px] rounded-full bg-current" style={{ height: `${h * 100}%` }} />
              ))}
            </span>
          </span>
          <span className="grid size-7 place-items-center rounded-full bg-muted text-faint-foreground">
            <ArrowUp className="size-4" />
          </span>
        </div>
      </Surface>
    </div>
  );
}

/* ── Chat wakeups: a reply that will report back, then the report ──── */

/** The wakeup in the art; a PR number reads the same in every locale. */
const WAKEUP_TITLE = "PR #128";

function ChatWakeupArt() {
  const { t } = useT("chat");
  const locale = useLocale();
  const ends = t(($) => $.wakeup.ends, {
    relative: new Intl.RelativeTimeFormat(locale, { numeric: "auto" }).format(24, "hour"),
  });
  return (
    <Surface className="top-4 left-6 w-[22rem]">
      <div className="px-4 pt-3">
        <div className="flex items-center gap-2">
          <span className="grid size-5 place-items-center rounded-full bg-brand/10 text-brand">
            <Bot className="size-3" />
          </span>
          <span className="text-label font-medium">{SAMPLE.agent}</span>
        </div>
        <div className="mt-2 pl-7">
          <TextLine words={[40, 56, 30, 48, 36]} />
          <TextLine words={[52, 34, 60, 28]} />
          <div className="mt-2 flex min-w-0 items-center gap-2 rounded-md border border-surface-border bg-surface px-2.5 py-1.5 text-caption">
            <AlarmClock className="size-3.5 shrink-0 text-brand" />
            <span className="min-w-0 flex-1 truncate">{t(($) => $.wakeup.card, { title: WAKEUP_TITLE })}</span>
            <span className="shrink-0 text-muted-foreground">{ends}</span>
          </div>
        </div>
        <div className="mt-3 flex items-center gap-2 pb-8 text-caption text-muted-foreground">
          <span className="h-px flex-1 bg-surface-border" />
          <AlarmClock className="size-3.5 shrink-0 text-brand" />
          <span className="min-w-0 truncate">{`${t(($) => $.wakeup.divider.condition)} · ${WAKEUP_TITLE}`}</span>
          <span className="h-px flex-1 bg-surface-border" />
        </div>
      </div>
    </Surface>
  );
}

/* ── Chat steering: typing into a reply that is still running ──────── */

function ChatSteeringArt() {
  const { t } = useT("chat");
  const { t: tIssues } = useT("issues");
  return (
    <>
      <Surface className="top-4 left-6 w-[21rem]">
        <div className="px-4 pt-3 pb-8">
          <div className="flex items-center gap-2">
            <span className="grid size-5 place-items-center rounded-full bg-brand/10 text-brand">
              <Bot className="size-3" />
            </span>
            <span className="text-label font-medium">{SAMPLE.agent}</span>
            <span className="flex items-center gap-1.5 text-caption text-muted-foreground">
              <span className="size-1.5 rounded-full bg-brand" />
              {t(($) => $.status_pill.tools.making_edits)}
            </span>
          </div>
          <div className="mt-2 pl-7">
            <TextLine words={[44, 30, 58, 36, 48]} />
          </div>
        </div>
      </Surface>
      <Surface className="top-[5.5rem] left-10 w-[21rem] bg-surface ring-brand/40">
        <p className="px-3 pt-2 text-caption text-brand">{tIssues(($) => $.comment.recipient_steer)}</p>
        <div className="flex h-7 items-center gap-1.5 px-3">
          {[38, 54, 26, 44].map((w) => (
            <span key={w} className="h-1.5 rounded-full bg-foreground/55" style={{ width: w }} />
          ))}
          <span className="h-4 w-px bg-foreground" />
        </div>
        <div className="flex h-9 items-center justify-end gap-1 px-2 pb-1 text-muted-foreground">
          <span className="grid size-7 place-items-center">
            <Paperclip className="size-4" />
          </span>
          <span className="grid size-7 place-items-center rounded-full bg-primary text-primary-foreground">
            <ArrowUp className="size-4" />
          </span>
        </div>
      </Surface>
    </>
  );
}

/* ── WeChat: the connect QR, then a private chat with the agent ─────── */

/** WeChat's own chat colors, so the conversation reads as WeChat in every theme. */
const WECHAT_GREEN = "#07c160";
const WECHAT_BUBBLE = "#95ec69";

function WeixinArt() {
  const { t } = useT("settings");
  return (
    <>
      <Surface className="top-4 left-6 w-[14rem]">
        <div className="flex flex-col items-center px-4 pt-3 pb-6 text-center">
          <span className="text-label font-semibold">{t(($) => $.channels.connect_title)}</span>
          <div className="mt-3 grid size-20 place-items-center rounded-md border bg-white">
            <QRCode value="https://multica.ai" size={64} />
          </div>
          <span className="mt-2 text-caption text-muted-foreground">{t(($) => $.weixin.scan_hint)}</span>
        </div>
      </Surface>
      <Surface className="top-10 left-[16.25rem] w-[9.5rem]">
        <div className="flex h-8 items-center gap-1.5 px-2.5">
          <WeChat className="size-3.5" style={{ color: WECHAT_GREEN }} />
          <span className="text-label font-medium">{SAMPLE.agent}</span>
        </div>
        <div className="flex flex-col gap-1.5 bg-muted/60 p-2 pb-8">
          <span className="ml-auto flex h-6 items-center rounded-md px-2" style={{ backgroundColor: WECHAT_BUBBLE }}>
            <span className="h-1.5 w-12 rounded-full bg-black/40" />
          </span>
          <span className="flex w-fit flex-col gap-1 rounded-md bg-surface-raised px-2 py-1.5 ring-1 ring-black/5 dark:ring-white/10">
            <span className="h-1.5 w-20 rounded-full bg-foreground/45" />
            <span className="h-1.5 w-14 rounded-full bg-foreground/45" />
          </span>
          <span className="flex w-fit items-center gap-1.5 rounded-md bg-surface-raised px-2 py-1.5 text-muted-foreground ring-1 ring-black/5 dark:ring-white/10">
            <Paperclip className="size-3" />
            <span className="h-1.5 w-12 rounded-full bg-foreground/45" />
          </span>
        </div>
      </Surface>
    </>
  );
}

/* ── Project folders: dragging a project into a sidebar folder ──────── */

const FOLDER_SAMPLE = { open: "Atlas", target: "Orbit", dragged: "API" };

function FolderTreeRow({ icon, label, className }: { icon: ReactNode; label: string; className?: string }) {
  return (
    <div className={cn("flex h-7 items-center gap-2 rounded-md px-3 text-label [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-muted-foreground", className)}>
      {icon}
      <span className="min-w-0 flex-1 truncate">{label}</span>
    </div>
  );
}

function ProjectFoldersArt() {
  const { t } = useT("layout");
  return (
    <>
      <Surface className="top-3 left-6 w-[15rem]">
        <div className="flex h-8 items-center gap-1 px-3">
          <span className="text-label font-medium">{t(($) => $.nav.projects)}</span>
          <ChevronDown className="size-3 text-muted-foreground" />
          <Plus className="ml-auto size-3.5 text-muted-foreground" />
        </div>
        <div className="space-y-px px-1 pb-8">
          <FolderTreeRow icon={<FolderOpen />} label={FOLDER_SAMPLE.open} />
          <div className="ml-5 space-y-px border-l border-surface-border pl-[5px]">
            <FolderTreeRow icon={<FolderKanban />} label={SAMPLE.webApp} />
            <FolderTreeRow icon={<FolderKanban />} label={SAMPLE.desktopApp} />
          </div>
          <FolderTreeRow icon={<Folder />} label={FOLDER_SAMPLE.target} className="bg-accent ring-1 ring-surface-border" />
        </div>
      </Surface>
      <Menu className="top-[7.6rem] left-[10.5rem] w-36 -rotate-3 py-0.5">
        <FolderTreeRow icon={<FolderKanban />} label={FOLDER_SAMPLE.dragged} />
      </Menu>
    </>
  );
}

/* ── Inbox page: the Inbox · Snoozed · Archived tabs over the list ──── */

function InboxTabsArt() {
  const { t } = useT("inbox");
  const tabs = [
    { id: "inbox", label: t(($) => $.page.title), count: 3 },
    { id: "snoozed", label: t(($) => $.list.snoozed_title), icon: <AlarmClock className="size-3" /> },
    { id: "archived", label: t(($) => $.list.archived_title), icon: <Archive className="size-3" /> },
  ];
  return (
    <Surface className="top-4 left-6 w-[19rem]">
      <div className="flex h-9 items-center gap-0.5 px-2">
        {tabs.map((tab, i) => (
          <span
            key={tab.id}
            className={cn(
              "flex h-6 items-center gap-1 rounded-md px-2 text-label whitespace-nowrap",
              i === 0 ? "bg-surface-selected font-medium text-foreground" : "text-muted-foreground",
            )}
          >
            {tab.icon}
            {tab.label}
            {tab.count !== undefined && <span className="text-brand tabular-nums">{tab.count}</span>}
          </span>
        ))}
      </div>
      <div className="px-1 pb-8">
        <InboxRowArt title={128} detail={92} agent active />
        <InboxRowArt title={104} detail={136} />
        <InboxRowArt title={140} detail={76} agent />
      </div>
    </Surface>
  );
}

/* ── Project overview: the tabs and the progress panel with its trend ── */

/** Done issues at the end of each recent week, rising toward the scope. */
const PROJECT_TREND = [1, 2, 2, 4, 5, 7, 8];
const PROJECT_SCOPE = 12;

function ProjectOverviewArt() {
  const { t } = useT("projects");
  const done = PROJECT_TREND[PROJECT_TREND.length - 1]!;
  const points = PROJECT_TREND.map((value, i) => `${(i / (PROJECT_TREND.length - 1)) * 100},${32 - (value / PROJECT_SCOPE) * 30}`).join(" ");
  return (
    <Surface className="top-4 left-6 w-[19.5rem]">
      <div className="flex h-9 items-center gap-4 border-b border-surface-border px-4 text-label whitespace-nowrap">
        <span className="flex h-full items-center border-b-2 border-foreground font-medium">{t(($) => $.detail.tab_overview)}</span>
        <span className="flex items-center gap-1 text-muted-foreground">
          {t(($) => $.detail.tab_issues)}
          <span className="tabular-nums">{PROJECT_SCOPE}</span>
        </span>
        <span className="text-muted-foreground">{t(($) => $.detail.tab_activity)}</span>
      </div>
      <div className="flex">
        <div className="min-w-0 flex-1 px-3 pt-3 pb-8">
          <TextLine words={[34, 46, 22]} />
          <TextLine words={[40, 28, 30]} />
          <TextLine words={[30, 44]} />
        </div>
        <div className="w-[9.5rem] shrink-0 border-l border-surface-border px-3 pt-3 pb-4">
          <div className="text-caption font-medium text-muted-foreground">{t(($) => $.detail.section_progress)}</div>
          <div className="mt-0.5 truncate text-label font-medium tabular-nums">
            {t(($) => $.detail.progress_panel.summary, { count: PROJECT_SCOPE, completed: done })}
          </div>
          <div className="mt-2 flex h-1.5 overflow-hidden rounded-full bg-muted">
            <span className="bg-info" style={{ width: `${(done / PROJECT_SCOPE) * 100}%` }} />
            <span className="bg-warning" style={{ width: `${(2 / PROJECT_SCOPE) * 100}%` }} />
          </div>
          <svg viewBox="0 0 100 32" preserveAspectRatio="none" className="mt-3 h-8 w-full overflow-visible text-info">
            <polyline points={points} fill="none" stroke="currentColor" strokeWidth="2" vectorEffect="non-scaling-stroke" />
          </svg>
        </div>
      </div>
    </Surface>
  );
}

/* ── Inbox triage: J/K/U keycaps and a Work panel row's right-click menu ── */

function InboxTriageArt() {
  const { t } = useT("inbox");
  const { t: tLayout } = useT("layout");
  return (
    <>
      <Surface className="top-4 left-6 w-[13.5rem]">
        <div className="flex h-8 items-center gap-1 px-3">
          <span className="text-label font-medium">{tLayout(($) => $.nav.inbox)}</span>
          <ChevronDown className="size-3 text-muted-foreground" />
          <span className="ml-auto text-caption text-muted-foreground tabular-nums">3</span>
        </div>
        <div className="px-1 pb-2">
          <InboxRowArt title={120} detail={88} agent />
          <InboxRowArt title={96} detail={128} active />
          <InboxRowArt title={136} detail={72} agent />
        </div>
      </Surface>
      <Menu className="top-[4.75rem] left-[9.75rem] w-44">
        <MenuItem icon={<CircleDot />} active>
          {t(($) => $.context_menu.mark_unread)}
        </MenuItem>
        <MenuItem icon={<Archive />}>{t(($) => $.context_menu.archive)}</MenuItem>
        <div className="mx-1 my-1 h-px bg-border" />
        <MenuItem icon={<Trash2 />} danger>
          {t(($) => $.context_menu.delete)}
        </MenuItem>
      </Menu>
      <div className="absolute top-5 right-5 flex gap-1.5">
        {["J", "K", "U"].map((key) => (
          <Kbd key={key} size="md" compact className="text-foreground">
            {key}
          </Kbd>
        ))}
      </div>
    </>
  );
}

/* ── Quick switch: frequent assignee chips in the New issue dialog, ⌥1–⌥3 ── */

const QUICK_SWITCH_ACTORS = [
  { name: SAMPLE.agent, squad: false },
  { name: "Scout", squad: false },
  { name: "Atlas", squad: true },
];

function ActorChipArt({ name, squad, selected }: { name: string; squad: boolean; selected?: boolean }) {
  return (
    <span
      className={cn(
        "inline-flex h-6 items-center gap-1.5 rounded-md pr-2 pl-1",
        selected ? "bg-surface-selected font-medium text-surface-selected-foreground" : "text-muted-foreground",
      )}
    >
      <span className="grid size-4 place-items-center rounded-full bg-brand/10 text-brand">
        {squad ? <Users className="size-2.5" /> : <Bot className="size-2.5" />}
      </span>
      {name}
    </span>
  );
}

function QuickSwitchArt() {
  const { t } = useT("modals");
  return (
    <>
      <Surface className="top-8 left-6 w-[24rem]">
        <div className="px-4 pt-3 text-caption font-medium">{t(($) => $.create_issue.dialog_breadcrumb)}</div>
        <div className="flex items-center gap-2 px-4 pt-2 text-caption whitespace-nowrap">
          <span className="text-muted-foreground">{t(($) => $.create_issue.assign_to)}</span>
          <span className="flex items-center gap-0.5">
            {QUICK_SWITCH_ACTORS.map((actor, i) => (
              <ActorChipArt key={actor.name} name={actor.name} squad={actor.squad} selected={i === 1} />
            ))}
          </span>
          <span className="grid size-6 place-items-center text-muted-foreground">
            <ChevronDown className="size-3.5" />
          </span>
        </div>
        <div className="px-3 pt-2 pb-12">
          <TextLine words={[44, 30, 58, 36, 48]} />
          <TextLine words={[52, 34]} />
        </div>
      </Surface>
      <div className="dark absolute top-[2.25rem] left-[10.5rem] z-10 inline-flex items-center gap-1.5 rounded-tooltip bg-(--tooltip) py-1 pr-1.5 pl-2.5 text-caption whitespace-nowrap text-tooltip-foreground shadow-(--tooltip-shadow)">
        {QUICK_SWITCH_ACTORS[1]!.name}
        <ShortcutKeycaps shortcut={createShortcutChord("2", { alt: true })} decorative />
      </div>
    </>
  );
}

/* ── Issue relations: Blocked by in the sidebar, with what starts next ── */

const RELATION_BLOCKERS = [
  { identifier: "MUL-12", ended: true, title: [44, 58] },
  { identifier: "MUL-15", ended: false, title: [52, 36] },
];

function IssueRelationsArt() {
  const { t } = useT("issues");
  const ended = RELATION_BLOCKERS.filter((b) => b.ended).length;
  return (
    <Surface className="top-5 left-6 w-[19rem]">
      <div className="flex h-8 items-center px-3">
        <span className="text-label font-medium">{t(($) => $.relations.title)}</span>
        <Plus className="ml-auto size-3.5 text-muted-foreground" />
      </div>
      <div className="px-1.5 pb-12">
        <div className="flex items-center gap-1.5 px-1.5 pb-0.5 text-caption font-medium text-muted-foreground">
          <Flag className="size-3.5 text-destructive" />
          <span className="truncate">{t(($) => $.relations.blocked_by)}</span>
          <span className="ml-auto shrink-0 font-normal tabular-nums">
            {t(($) => $.waiting.marker_ended, { finished: ended, total: RELATION_BLOCKERS.length })}
          </span>
        </div>
        {RELATION_BLOCKERS.map((blocker) => (
          <div key={blocker.identifier} className="flex h-7 items-center gap-1.5 px-1.5 text-label">
            {blocker.ended ? (
              <CircleCheck className="size-3.5 shrink-0 text-success" />
            ) : (
              <CircleDot className="size-3.5 shrink-0 text-warning" />
            )}
            <span className="shrink-0 text-muted-foreground">{blocker.identifier}</span>
            <TextLine words={blocker.title} />
          </div>
        ))}
        <p className="px-1.5 pt-1 text-caption text-muted-foreground">
          {t(($) => $.waiting.marker_auto_start, { name: SAMPLE.agent })}
        </p>
      </div>
    </Surface>
  );
}

/* ── Workspace docs: the Docs tree and a passage picked for a comment ── */

const DOCS_SAMPLE = { folder: "Runbooks", doc: "Deploy", other: "Onboarding" };

function DocsArt() {
  const { t } = useT("docs");
  const { t: tLayout } = useT("layout");
  return (
    <>
      <Surface className="top-4 left-6 flex w-[21.5rem]">
        <div className="w-[9rem] shrink-0 border-r border-surface-border px-1 pt-1 pb-8">
          <div className="flex h-7 items-center px-2 text-label font-medium">
            {tLayout(($) => $.nav.docs)}
            <Plus className="ml-auto size-3.5 text-muted-foreground" />
          </div>
          <FolderTreeRow icon={<FolderOpen />} label={DOCS_SAMPLE.folder} className="px-2" />
          <FolderTreeRow icon={<FileText />} label={DOCS_SAMPLE.doc} className="bg-accent pl-5" />
          <FolderTreeRow icon={<FileText />} label={DOCS_SAMPLE.other} className="px-2" />
        </div>
        <div className="min-w-0 flex-1 px-3 pt-3">
          <div className="flex items-center gap-1.5">
            <span className="truncate text-label font-medium">{DOCS_SAMPLE.doc}</span>
            <span className="ml-auto inline-flex h-5 shrink-0 items-center gap-1 rounded-md bg-success/10 px-1.5 text-micro font-medium text-success">
              <span className="size-1.5 rounded-full bg-success" />
              {t(($) => $.editor.live)}
            </span>
          </div>
          <div className="mt-3">
            <TextLine words={[30, 42, 24]} />
            <TextLine words={[40, 26, 32]} />
            <TextLine words={[22, 36, 28, 18]} selected={[1, 2]} />
            <TextLine words={[34, 44]} />
          </div>
        </div>
      </Surface>
      <Menu className="top-[4.05rem] left-[13.5rem] flex items-center py-0.5">
        <MenuItem icon={<MessageSquare />}>{t(($) => $.comments.add)}</MenuItem>
      </Menu>
    </>
  );
}

/* ── Pinned comments: the pinned list atop Activity, and Pin to top ── */

function CommentAvatarArt({ agent, name }: { agent?: boolean; name: string }) {
  return agent ? (
    <span className="grid size-5 shrink-0 place-items-center rounded-full bg-brand/10 text-brand">
      <Bot className="size-3" />
    </span>
  ) : (
    <span className="grid size-5 shrink-0 place-items-center rounded-full bg-muted text-micro font-medium text-muted-foreground">
      {name.charAt(0)}
    </span>
  );
}

function PinnedRowArt({ agent, name, preview }: { agent?: boolean; name: string; preview: number[] }) {
  return (
    <div className="flex h-7 items-center gap-2 px-2.5">
      <Pin className="size-3 shrink-0 text-muted-foreground" />
      <CommentAvatarArt agent={agent} name={name} />
      <span className="shrink-0 text-label font-medium">{name}</span>
      <div className="min-w-0 overflow-hidden">
        <TextLine words={preview} />
      </div>
    </div>
  );
}

function PinnedCommentsArt() {
  const { t } = useT("issues");
  return (
    <>
      <Surface className="top-4 left-6 w-[24rem]">
        <div className="flex h-7 items-center px-3 pt-1 text-label font-medium">
          {t(($) => $.detail.activity_section)}
        </div>
        <div className="mx-3 mt-1 overflow-hidden rounded-lg ring-1 ring-border">
          <PinnedRowArt agent name={SAMPLE.agent} preview={[56, 38, 64, 30]} />
          <div className="border-t border-border/50">
            <PinnedRowArt name={SAMPLE.author} preview={[44, 60, 30, 48]} />
          </div>
        </div>
        <div className="px-3 pt-3 pb-8">
          <div className="flex items-center gap-2">
            <CommentAvatarArt agent name={SAMPLE.agent} />
            <span className="text-label font-medium">{SAMPLE.agent}</span>
          </div>
          <div className="mt-1 pl-7">
            <TextLine words={[40, 56, 30, 48, 36]} />
            <TextLine words={[52, 34, 60]} />
          </div>
        </div>
      </Surface>
      <Menu className="top-[8.5rem] left-[9rem] flex items-center py-0.5">
        <MenuItem icon={<Pin />} active>
          {t(($) => $.comment.pin.pin_action)}
        </MenuItem>
      </Menu>
    </>
  );
}

/* ── Block editing: a tip callout, a block handle, and the / menu ──── */

function BlockEditingArt() {
  const { t } = useT("editor");
  return (
    <>
      <Surface className="top-4 left-6 w-[24rem]">
        <div className="space-y-1.5 pt-2 pr-3 pb-8 pl-6">
          <div className="relative">
            <GripVertical className="absolute top-[3px] -left-5 size-3.5 text-muted-foreground" />
            <TextLine words={[44, 58, 32, 50]} />
          </div>
          <div className="flex items-center gap-2 rounded-md border border-success/25 bg-success/10 px-2 py-1.5">
            <Lightbulb className="size-3.5 shrink-0 text-success" />
            <TextLine words={[52, 36, 60, 28]} />
          </div>
          <div className="flex h-5 items-center px-[3px] text-label">
            /
            <span className="ml-px h-3.5 w-px bg-foreground" />
          </div>
          <div>
            <TextLine words={[60, 40, 52, 36]} />
            <TextLine words={[48, 30, 56]} />
          </div>
        </div>
      </Surface>
      <Menu className="top-[6.85rem] left-12 w-40">
        <MenuItem icon={<Info />} active>
          {t(($) => $.block_menu.blocks.callout)}
        </MenuItem>
        <MenuItem icon={<ChevronRight />}>{t(($) => $.block_menu.blocks.toggle)}</MenuItem>
      </Menu>
    </>
  );
}

/* ── Multica MCP: the endpoint URL, and a comment an MCP client posted ── */

function MulticaMcpArt() {
  const { t } = useT("settings");
  const { t: tIssues } = useT("issues");
  return (
    <>
      <Surface className="top-4 left-6 w-[21.5rem]">
        <div className="px-4 pt-3 pb-10">
          <div className="flex items-center gap-2">
            <span className="text-label font-medium">{t(($) => $.multica_mcp.endpoint_label)}</span>
            <span className="ml-auto inline-flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground">
              <span className="size-1.5 rounded-full bg-success" />
              {t(($) => $.multica_mcp.oauth_badge)}
            </span>
          </div>
          <div className="mt-3 flex items-center gap-2">
            <span className="min-w-0 flex-1 truncate rounded-md border border-surface-border bg-muted/50 px-2.5 py-1.5 font-mono text-caption">
              {SAMPLE.mcpUrl}
            </span>
            <span className="inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 text-caption font-medium ring-1 ring-border">
              <Copy className="size-3.5" />
              {t(($) => $.multica_mcp.copy_url)}
            </span>
          </div>
        </div>
      </Surface>
      <Menu className="top-[5.9rem] left-[5.5rem] w-[16rem] p-3">
        <div className="flex items-center gap-2">
          <CommentAvatarArt name={SAMPLE.author} />
          <span className="shrink-0 text-label font-medium">{SAMPLE.author}</span>
          <span className="inline-flex min-w-0 items-center truncate rounded-sm border border-border bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground">
            {tIssues(($) => $.comment.mcp_source.badge_with_client, { client: t(($) => $.multica_mcp.clients.claude) })}
          </span>
        </div>
        <div className="mt-1 pl-7">
          <TextLine words={[40, 56, 30, 44]} />
        </div>
      </Menu>
    </>
  );
}

/* ── Workflow routing: a step reference in the instructions, Next step by instructions ── */

function StepRefArt({ status, label }: { status: "in_review" | "blocked"; label: string }) {
  return (
    <span className="mx-[3px] inline-flex h-5 shrink-0 items-center gap-1 rounded-md bg-muted px-1.5 text-label font-medium whitespace-nowrap">
      <StatusIcon status={status} className="size-3.5" />
      {label}
    </span>
  );
}

function WorkflowRoutingArt() {
  const { t } = useT("issues");
  return (
    <Surface className="top-4 left-6 w-[21rem]">
      <div className="px-4 pt-3 pb-10">
        <span className="text-caption font-medium">{t(($) => $.workflows.handoff.instructions)}</span>
        <div className="mt-1.5 rounded-md border border-input">
          <div className="flex items-center overflow-hidden px-2 py-1.5">
            <TextLine words={[30, 44]} />
            <StepRefArt status="in_review" label={t(($) => $.status.in_review)} />
            <TextLine words={[26, 40, 34]} />
          </div>
          <div className="mx-2 flex items-center gap-2 border-t border-surface-border py-1.5 text-caption">
            <span className="shrink-0 font-medium text-brand">{t(($) => $.workflows.handoff.ref_insert)}</span>
            <span className="truncate text-muted-foreground">{t(($) => $.workflows.handoff.ref_insert_hint)}</span>
          </div>
        </div>
        <div className="mt-3 flex items-center justify-between gap-3 border-t border-surface-border pt-3">
          <span className="text-caption font-medium">{t(($) => $.workflows.handoff.next_step)}</span>
          <span className="inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-caption font-medium ring-1 ring-border">
            {t(($) => $.workflows.handoff.route_instructions)}
            <ChevronDown className="size-3.5 text-muted-foreground" />
          </span>
        </div>
      </div>
    </Surface>
  );
}

/* ── Billing: the Business plan card and the free trial offer ──────── */

function BillingPlansArt() {
  const { t } = useT("billing");
  const features = [
    t(($) => $.workspace.upgrade.features.business_everything),
    t(($) => $.workspace.upgrade.features.business_access),
  ];
  return (
    <>
      <Surface className="top-3 left-6 w-[21rem]">
        <div className="px-4 pt-3 pb-10">
          <div className="flex items-center gap-2">
            <span className="text-body font-semibold">{t(($) => $.workspace.plan.business)}</span>
            <span className="inline-flex h-5 shrink-0 items-center rounded-md bg-primary px-1.5 text-micro font-medium text-primary-foreground">
              {t(($) => $.workspace.upgrade.recommended)}
            </span>
          </div>
          <ul className="mt-2 space-y-1">
            {features.map((feature) => (
              <li key={feature} className="flex items-center gap-2 text-caption">
                <Check className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="truncate">{feature}</span>
              </li>
            ))}
          </ul>
        </div>
      </Surface>
      <Menu className="top-[6.125rem] left-[5.5rem] w-[16.5rem] p-2">
        <div className="flex h-5 items-center px-0.5">
          <span className="truncate text-label font-medium">{t(($) => $.launch.card_title)}</span>
        </div>
        <span className="mt-1.5 flex h-6 items-center justify-center rounded-md bg-primary px-2 text-caption font-medium whitespace-nowrap text-primary-foreground">
          {t(($) => $.launch.start)}
        </span>
      </Menu>
    </>
  );
}

/* ── Agent questions: a question card an agent posted on an issue ──── */

function QuestionOptionArt({ selected, children }: { selected?: boolean; children: ReactNode }) {
  return (
    <div className={cn("flex h-6 items-center gap-2 rounded-md px-2", selected && "bg-brand/7 dark:bg-brand/12")}>
      <span
        className={cn(
          "grid size-4 shrink-0 place-items-center rounded-full border",
          selected ? "border-brand bg-brand" : "border-input bg-background",
        )}
      >
        {selected && <span className="size-1.5 rounded-full bg-brand-foreground" />}
      </span>
      {children}
    </div>
  );
}

function AgentQuestionArt() {
  const { t } = useT("issues");
  return (
    <Surface className="top-5 left-6 w-[21.5rem]">
      <div className="px-2 pt-3 pb-1.5">
        <div className="px-1">
          <TextLine words={[52, 36, 44]} />
        </div>
        <div className="mt-1 space-y-0.5">
          <QuestionOptionArt selected>
            <span className="h-1.5 w-20 shrink-0 rounded-full bg-foreground/55" />
            <span className="truncate rounded-xs bg-muted px-1 text-micro font-medium text-muted-foreground">
              {t(($) => $.comment.question.recommended)}
            </span>
          </QuestionOptionArt>
          <QuestionOptionArt>
            <span className="truncate text-label">{t(($) => $.comment.question.other)}</span>
          </QuestionOptionArt>
        </div>
      </div>
      <div className="flex items-center gap-2 border-t border-surface-border px-3 py-1.5">
        <CommentAvatarArt agent name={SAMPLE.agent} />
        <span className="line-clamp-2 min-w-0 text-caption text-muted-foreground">
          {t(($) => $.comment.question.continues, { name: SAMPLE.agent })}
        </span>
        <span className="ml-auto inline-flex h-6 shrink-0 items-center rounded-md bg-primary px-2 text-caption font-medium whitespace-nowrap text-primary-foreground">
          {t(($) => $.comment.question.submit)}
        </span>
      </div>
    </Surface>
  );
}

/* ── $ skills: the skill picker over a comment being typed ─────────── */

const SKILL_SAMPLE = { query: "co", enabled: "code-review", workspace: "copywriting" };

function SkillPickerRowArt({ name, active }: { name: string; active?: boolean }) {
  return (
    <div className={cn("flex h-7 items-center gap-2 rounded-md px-2 text-caption", active && "bg-accent")}>
      <SkillIcon className="size-3.5 shrink-0 text-muted-foreground" />
      <span className="truncate font-mono font-medium">${name}</span>
    </div>
  );
}

function SkillTriggerArt() {
  const { t } = useT("editor");
  return (
    <>
      <Surface className="top-3 left-6 w-[22rem]">
        <div className="flex items-center px-3 pt-3 pb-24">
          <TextLine words={[36, 24]} />
          <span className="flex h-5 items-center px-[3px] font-mono text-label text-info">
            ${SKILL_SAMPLE.query}
            <span className="ml-px h-3.5 w-px bg-foreground" />
          </span>
        </div>
      </Surface>
      <Menu className="top-12 left-[5rem] w-[18rem]">
        <div className="px-2 py-0.5 text-micro font-medium text-muted-foreground">
          {t(($) => $.skill_picker.group_enabled)}
        </div>
        <SkillPickerRowArt name={SKILL_SAMPLE.enabled} active />
        <div className="px-2 py-0.5 text-micro font-medium text-muted-foreground">
          {t(($) => $.skill_picker.group_workspace)}
        </div>
        <SkillPickerRowArt name={SKILL_SAMPLE.workspace} />
      </Menu>
    </>
  );
}

/* ── Files beside the conversation: an issue thread and a docked file ── */

const FILE_SPLIT_SAMPLE = { file: "report.md" };

function FileSplitArt() {
  const { t } = useT("editor");
  return (
    <Surface className="top-4 left-6 flex w-[22rem]">
      <div className="w-[9rem] shrink-0 px-3 pt-3 pb-10">
        <div className="flex items-center gap-2">
          <CommentAvatarArt agent name={SAMPLE.agent} />
          <span className="truncate text-label font-medium">{SAMPLE.agent}</span>
        </div>
        <div className="mt-1.5 pl-7">
          <TextLine words={[34, 46]} />
          <div className="mt-1 flex h-6 items-center gap-1.5 rounded-md bg-accent px-1.5 text-caption ring-1 ring-border">
            <FileText className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate font-medium">{FILE_SPLIT_SAMPLE.file}</span>
          </div>
        </div>
        <div className="mt-4 flex h-9 items-start rounded-lg px-2 pt-2 ring-1 ring-border">
          <span className="flex h-3.5 items-center">
            <span className="h-1.5 w-14 rounded-full bg-foreground/55" />
            <span className="ml-px h-3.5 w-px bg-foreground" />
          </span>
        </div>
      </div>
      <div className="relative w-px shrink-0 bg-surface-border">
        <span className="absolute top-16 -left-0.5 h-6 w-[5px] rounded-full bg-muted-foreground/40" />
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex h-9 items-center gap-1 border-b border-surface-border px-2 text-caption">
          <span className="flex min-w-0 items-center gap-1 text-muted-foreground">
            <ArrowLeft className="size-3.5 shrink-0" />
            <span className="truncate">{t(($) => $.attachment.properties_and_files)}</span>
          </span>
          <span className="mx-1 h-3.5 w-px shrink-0 bg-border" />
          <FileText className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="shrink-0 font-medium">{FILE_SPLIT_SAMPLE.file}</span>
        </div>
        <div className="px-3 pt-3">
          <span className="block h-2 w-24 rounded-full bg-foreground/70" />
          <div className="mt-2">
            <TextLine words={[30, 44, 26]} />
            <TextLine words={[42, 24, 34]} />
            <TextLine words={[26, 38, 30]} />
            <TextLine words={[36, 28]} />
          </div>
        </div>
      </div>
    </Surface>
  );
}

/* ── Natural dates: a time typed into Snooze and the moment it means ── */

/** What someone would type; Chinese locales get the product's own example. */
function naturalDateSample(locale: string) {
  if (locale === "zh-Hant") return "週五下午3點";
  if (locale === "zh-Hans") return "周五下午3点";
  return "fri 3pm";
}

function NaturalDatesArt() {
  const { t } = useT("inbox");
  const { t: tLayout } = useT("layout");
  const sample = naturalDateSample(useLocale());
  const { typed } = useSnoozeChoices(sample);
  return (
    <>
      <Surface className="top-4 left-6 w-[15rem]">
        <div className="flex h-8 items-center gap-1 px-3">
          <span className="text-label font-medium">{tLayout(($) => $.nav.inbox)}</span>
          <ChevronDown className="size-3 text-muted-foreground" />
          <span className="ml-auto text-caption text-muted-foreground tabular-nums">2</span>
        </div>
        <div className="px-1 pb-2">
          <InboxRowArt title={120} detail={88} agent active />
          <InboxRowArt title={96} detail={128} />
          <InboxRowArt title={136} detail={72} agent />
        </div>
      </Surface>
      <Menu className="top-[2.75rem] left-[5.25rem] w-[18rem]">
        <div className="flex h-7 items-center px-2 text-body">
          {sample}
          <span className="ml-px h-3.5 w-px bg-foreground" />
        </div>
        <div className="-mx-1 my-1 h-px bg-border" />
        {typed && (
          <div className="flex h-7 items-center gap-2 rounded-md bg-accent px-2 text-label">
            <Clock className="size-3.5 shrink-0 text-brand" />
            <span className="min-w-0 flex-1 truncate">{typed.label}</span>
          </div>
        )}
        <div className="flex h-7 items-center gap-2 rounded-md px-2 text-label">
          <CalendarDays className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="truncate">{t(($) => $.snooze.pick_time)}</span>
        </div>
      </Menu>
    </>
  );
}

/* ── New issue: a blank title over a description, and the issue it becomes ── */

const NEW_ISSUE_SAMPLE = { identifier: "MUL-128" };

function CreateIssueArt() {
  const { t } = useT("modals");
  return (
    <>
      <Surface className="top-5 left-6 w-[24rem]">
        <div className="px-4 pt-3 text-caption font-medium">{t(($) => $.create_issue.dialog_breadcrumb)}</div>
        <div className="max-w-[21.5rem] truncate px-4 pt-2 text-label font-medium text-muted-foreground">
          {t(($) => $.create_issue.title_placeholder_auto)}
        </div>
        <div className="px-[13px] pt-1 pb-16">
          <TextLine words={[44, 62, 30, 54, 38]} />
          <div className="flex items-center">
            <TextLine words={[58, 36, 48]} />
            <span className="h-3.5 w-px bg-foreground" />
          </div>
        </div>
      </Surface>
      <Menu className="top-[7.75rem] left-[5.5rem] flex h-9 w-[16rem] items-center gap-2 px-2.5">
        <StatusIcon status="todo" className="size-3.5 shrink-0" />
        <span className="shrink-0 text-label text-muted-foreground">{NEW_ISSUE_SAMPLE.identifier}</span>
        <span className="h-1.5 w-28 rounded-full bg-foreground/55" />
      </Menu>
    </>
  );
}

/* ── Two-step verification: the two methods in profile settings ────── */

function TwoFactorMethodArt({
  icon,
  label,
  detail,
  action,
  primary,
}: {
  icon: ReactNode;
  label: string;
  detail: number;
  action: string;
  primary?: boolean;
}) {
  return (
    <div className="flex items-center gap-2 px-3 py-2 [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-muted-foreground">
      {icon}
      <div className="min-w-0 flex-1">
        <div className="truncate text-label font-medium">{label}</div>
        <span className="mt-1.5 mb-1 block h-1.5 rounded-full bg-muted-foreground/30" style={{ width: detail }} />
      </div>
      <span
        className={cn(
          "inline-flex h-6 shrink-0 items-center rounded-md px-2 text-caption font-medium whitespace-nowrap",
          primary ? "bg-primary text-primary-foreground" : "ring-1 ring-border",
        )}
      >
        {action}
      </span>
    </div>
  );
}

function TwoFactorArt() {
  const { t } = useT("settings");
  return (
    <Surface className="top-4 left-6 w-[22rem]">
      <div className="px-2 pt-3 pb-10">
        <span className="px-1 text-body font-semibold">{t(($) => $.account.two_factor.title)}</span>
        <div className="mt-2 rounded-lg ring-1 ring-border">
          <TwoFactorMethodArt
            icon={<KeyRound />}
            label={t(($) => $.account.two_factor.passkey_label)}
            detail={96}
            action={t(($) => $.account.two_factor.add_passkey)}
            primary
          />
          <div className="mx-3 h-px bg-surface-border" />
          <TwoFactorMethodArt
            icon={<Smartphone />}
            label={t(($) => $.account.two_factor.authenticator_label)}
            detail={120}
            action={t(($) => $.account.two_factor.turn_on)}
          />
        </div>
      </div>
    </Surface>
  );
}

/* ── Wake on delivery: the wakeup label beside Sub-issues and its timing ── */

function WakeOnDeliveryArt() {
  const { t } = useT("issues");
  return (
    <>
      <Surface className="top-3 left-6 w-[22rem]">
        <div className="flex h-9 items-center gap-2 px-3">
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="shrink-0 text-label font-medium">{t(($) => $.detail.sub_issues_label)}</span>
          <span className="flex h-6 min-w-0 items-center gap-1 rounded-md bg-accent px-1.5 text-caption text-muted-foreground">
            <BellToggleIcon active className="size-3.5 shrink-0" />
            <span className="truncate">{t(($) => $.wakeups.system.chip_wake_delivered, { name: SAMPLE.agent })}</span>
          </span>
        </div>
        <div className="px-3 pb-8">
          {[128, 96, 144, 112].map((width) => (
            <div key={width} className="flex h-7 items-center gap-2">
              <StatusIcon status="in_review" className="size-3.5 shrink-0" />
              <span className="h-1.5 rounded-full bg-muted-foreground/30" style={{ width }} />
            </div>
          ))}
        </div>
      </Surface>
      <Menu className="top-[3.25rem] left-[7.5rem] w-[15rem]">
        <div className="flex h-6 items-center px-2 text-caption text-muted-foreground">
          {t(($) => $.wakeups.system.timing)}
        </div>
        <div className="flex h-7 items-center justify-between gap-2 rounded-md bg-accent px-2 text-label">
          <span className="truncate">{t(($) => $.wakeups.system.timing_delivered)}</span>
          <Check className="size-3.5 shrink-0" />
        </div>
        <div className="flex h-7 items-center px-2 text-label">
          <span className="truncate">{t(($) => $.wakeups.system.timing_closed)}</span>
        </div>
        <div className="flex h-7 items-center px-2 text-label">
          <span className="truncate">{t(($) => $.wakeups.system.timing_off)}</span>
        </div>
      </Menu>
    </>
  );
}

/* ── New project page: your chat with the lead, beside the project's issues ── */

function ProjectPageArt() {
  const { t } = useT("projects");
  const issues = [
    { status: "done", title: t(($) => $.feature_intro.preview.issue_1) },
    { status: "in_progress", title: t(($) => $.feature_intro.preview.issue_2) },
    { status: "todo", title: t(($) => $.feature_intro.preview.issue_3) },
  ] as const;
  return (
    <Surface className="inset-x-2.5 top-2.5 -bottom-3 flex text-micro">
      <div className="flex w-[10.25rem] shrink-0 flex-col">
        <div className="flex h-8 shrink-0 items-center gap-1.5 border-b border-surface-border px-2.5">
          <ProjectIcon size="sm" />
          <span className="truncate text-caption font-medium">{SAMPLE.webApp}</span>
        </div>
        <div className="flex min-h-0 flex-1 flex-col gap-1.5 px-2.5 pt-1.5">
          <div className="self-end rounded-md bg-accent px-1.5 py-1">
            <p className="line-clamp-3">{t(($) => $.feature_intro.preview.user_message)}</p>
          </div>
          <div>
            <div className="flex items-center gap-1.5 font-medium">
              <span className="grid size-4 shrink-0 place-items-center rounded-full bg-brand/10 text-brand">
                <Bot className="size-2.5" />
              </span>
              {SAMPLE.lead}
            </div>
            <p className="mt-0.5 truncate">{t(($) => $.feature_intro.preview.agent_reply)}</p>
          </div>
          <div className="mt-auto mb-[1.125rem] flex h-6 shrink-0 items-center justify-end rounded-md px-0.5 ring-1 ring-surface-border">
            <span className="grid size-5 place-items-center rounded-full bg-brand text-white">
              <ArrowUp className="size-3" />
            </span>
          </div>
        </div>
      </div>
      <div className="min-w-0 flex-1 border-l border-surface-border">
        <div className="flex h-8 items-center border-b border-surface-border px-2">
          <div className="flex h-6 min-w-0 items-center rounded-md bg-muted p-0.5 whitespace-nowrap text-muted-foreground">
            <span className="truncate px-1.5">{t(($) => $.workbench.tab_overview)}</span>
            <span className="flex h-5 shrink-0 items-center gap-1 rounded-sm bg-surface-raised px-1.5 font-medium text-foreground shadow-surface">
              {t(($) => $.workbench.tab_issues)}
              <span className="font-normal tabular-nums">{issues.length}</span>
            </span>
          </div>
        </div>
        <div className="pt-1 pr-1.5 pl-2.5">
          {issues.map((issue) => (
            <div key={issue.status} className="flex h-8 items-center gap-1.5">
              <StatusIcon status={issue.status} className="size-3.5 shrink-0" />
              <span className="min-w-0 truncate">{issue.title}</span>
            </div>
          ))}
        </div>
      </div>
    </Surface>
  );
}

/* ── Project check-ins: the switch, then how often ─────────────────── */

const CHECKIN_INTERVALS = ["1800", "3600", "14400", "86400"] as const;
const CHECKIN_SAMPLE = "14400";

function ProjectCheckinArt() {
  const { t } = useT("projects");
  return (
    <>
      <Surface className="top-3 left-6 w-[20rem]">
        <div className="flex items-center gap-2 px-3 pt-3">
          <div className="min-w-0 flex-1">
            <div className="truncate text-label font-medium">{t(($) => $.wakeup.project)}</div>
            <div className="truncate text-caption text-muted-foreground">
              {t(($) => $.wakeup.every, { interval: t(($) => $.wakeup.intervals[CHECKIN_SAMPLE]) })}
            </div>
          </div>
          <Settings2 className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="flex h-4 w-7 shrink-0 items-center justify-end rounded-full bg-brand p-0.5">
            <span className="size-3 rounded-full bg-white" />
          </span>
        </div>
        <p className="px-3 pt-2 pb-16 text-caption text-muted-foreground">{t(($) => $.wakeup.description)}</p>
      </Surface>
      <Menu className="top-[6.375rem] left-9 w-[19rem] p-2">
        <div className="truncate px-1 pb-1.5 text-caption text-muted-foreground">{t(($) => $.wakeup.frequency)}</div>
        <div className="flex rounded-md bg-muted p-0.5">
          {CHECKIN_INTERVALS.map((seconds) => (
            <span
              key={seconds}
              className={cn(
                "flex h-6 min-w-0 flex-1 items-center justify-center rounded-sm px-0.5 text-caption whitespace-nowrap",
                seconds === CHECKIN_SAMPLE ? "bg-surface-raised font-medium shadow-surface" : "text-muted-foreground",
              )}
            >
              {t(($) => $.wakeup.intervals[seconds])}
            </span>
          ))}
        </div>
      </Menu>
    </>
  );
}

export const THEMES_HERO: WhatsNewHero = { ground: "orange", Art: ThemesArt };
export const ENVIRONMENTS_HERO: WhatsNewHero = { ground: "ice", Art: EnvironmentsArt };
export const ANNOTATIONS_HERO: WhatsNewHero = { ground: "lime", Art: AnnotationsArt };
export const SNOOZE_HERO: WhatsNewHero = { ground: "brand", Art: SnoozeArt };
export const VOICE_HERO: WhatsNewHero = { ground: "orange", Art: VoiceArt };
export const CHAT_WAKEUP_HERO: WhatsNewHero = { ground: "lime", Art: ChatWakeupArt };
export const CHAT_STEERING_HERO: WhatsNewHero = { ground: "orange", Art: ChatSteeringArt };
export const WEIXIN_HERO: WhatsNewHero = { ground: "ice", Art: WeixinArt };
export const PROJECT_FOLDERS_HERO: WhatsNewHero = { ground: "brand", Art: ProjectFoldersArt };
export const INBOX_TABS_HERO: WhatsNewHero = { ground: "lime", Art: InboxTabsArt };
export const PROJECT_OVERVIEW_HERO: WhatsNewHero = { ground: "ice", Art: ProjectOverviewArt };
export const INBOX_TRIAGE_HERO: WhatsNewHero = { ground: "orange", Art: InboxTriageArt };
export const QUICK_SWITCH_HERO: WhatsNewHero = { ground: "lime", Art: QuickSwitchArt };
export const ISSUE_RELATIONS_HERO: WhatsNewHero = { ground: "ice", Art: IssueRelationsArt };
export const DOCS_HERO: WhatsNewHero = { ground: "brand", Art: DocsArt };
export const PINNED_COMMENTS_HERO: WhatsNewHero = { ground: "orange", Art: PinnedCommentsArt };
export const BLOCK_EDITING_HERO: WhatsNewHero = { ground: "lime", Art: BlockEditingArt };
export const MULTICA_MCP_HERO: WhatsNewHero = { ground: "ice", Art: MulticaMcpArt };
export const WORKFLOW_ROUTING_HERO: WhatsNewHero = { ground: "brand", Art: WorkflowRoutingArt };
export const BILLING_HERO: WhatsNewHero = { ground: "lime", Art: BillingPlansArt };
export const AGENT_QUESTIONS_HERO: WhatsNewHero = { ground: "orange", Art: AgentQuestionArt };
export const SKILL_TRIGGER_HERO: WhatsNewHero = { ground: "ice", Art: SkillTriggerArt };
export const FILE_SPLIT_HERO: WhatsNewHero = { ground: "brand", Art: FileSplitArt };
export const NATURAL_DATES_HERO: WhatsNewHero = { ground: "lime", Art: NaturalDatesArt };
export const CREATE_ISSUE_HERO: WhatsNewHero = { ground: "ice", Art: CreateIssueArt };
export const TWO_FACTOR_HERO: WhatsNewHero = { ground: "brand", Art: TwoFactorArt };
export const WAKE_ON_DELIVERY_HERO: WhatsNewHero = { ground: "orange", Art: WakeOnDeliveryArt };
export const PROJECT_PAGE_HERO: WhatsNewHero = { ground: "brand", Art: ProjectPageArt };
export const PROJECT_CHECKIN_HERO: WhatsNewHero = { ground: "lime", Art: ProjectCheckinArt };
