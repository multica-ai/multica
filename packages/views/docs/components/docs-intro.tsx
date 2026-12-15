"use client";

import { Check, FileText, Folder, History, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { formatAvatarEmoji } from "@multica/ui/lib/avatar-emoji";
import { cn } from "@multica/ui/lib/utils";
import {
  FeatureIntro,
  FeatureIntroCarousel,
  IntroArtCard,
  IntroArtConnector,
} from "../../layout/feature-intro";
import { useT } from "../../i18n";

const AUTHOR = { name: "Mia", initials: "M" };
const AGENT = { name: "Turing", initials: "T", avatarUrl: formatAvatarEmoji("🧩"), isAgent: true };

export function DocsIntro({
  onCreate,
  creating = false,
}: {
  onCreate: () => void;
  creating?: boolean;
}) {
  const { t } = useT("docs");

  return (
    <FeatureIntro
      icon={FileText}
      label={t(($) => $.kb)}
      title={t(($) => $.intro.title)}
      description={t(($) => $.intro.description)}
      docs="workspace-docs"
      columns={[t(($) => $.editor.title_label)]}
      action={
        <Button onClick={onCreate} disabled={creating}>
          <Plus aria-hidden="true" />
          {t(($) => $.actions.new_doc)}
        </Button>
      }
    >
      <FeatureIntroCarousel
        label={t(($) => $.intro.title)}
        slides={[
          {
            id: "library",
            title: t(($) => $.intro.slides.library.title),
            description: t(($) => $.intro.slides.library.description),
            art: <LibraryArt />,
          },
          {
            id: "agents",
            title: t(($) => $.intro.slides.agents.title),
            description: t(($) => $.intro.slides.agents.description),
            art: <AgentsArt />,
          },
          {
            id: "history",
            title: t(($) => $.intro.slides.history.title),
            description: t(($) => $.intro.slides.history.description),
            art: <HistoryArt />,
          },
        ]}
      />
    </FeatureIntro>
  );
}

function LibraryArt() {
  const { t } = useT("docs");
  const tasks = [
    { done: true, label: t(($) => $.intro.art.task_accounts) },
    { done: true, label: t(($) => $.intro.art.task_guide) },
    { done: false, label: t(($) => $.intro.art.task_issue) },
  ];
  return (
    <IntroArtCard className="p-3">
      <div className="flex items-center gap-1.5 text-muted-foreground">
        <Folder className="size-3.5 shrink-0" />
        <span className="truncate">{t(($) => $.intro.art.folder)}</span>
      </div>
      <div className="mt-2 truncate text-body font-semibold">{t(($) => $.intro.art.doc_title)}</div>
      <div className="mt-1 truncate text-muted-foreground">{t(($) => $.intro.art.doc_meta)}</div>
      <div className="mt-3 font-medium">{t(($) => $.intro.art.heading)}</div>
      <div className="mt-1">
        {tasks.map(({ done, label }) => (
          <div key={label} className="flex items-center gap-2 py-1">
            {done ? (
              <span className="flex size-3.5 shrink-0 items-center justify-center rounded-sm bg-brand text-brand-foreground">
                <Check className="size-3" />
              </span>
            ) : (
              <span className="size-3.5 shrink-0 rounded-sm ring-1 ring-border" />
            )}
            <span className={cn("truncate", done && "text-muted-foreground")}>{label}</span>
          </div>
        ))}
      </div>
    </IntroArtCard>
  );
}

function AgentsArt() {
  const { t } = useT("docs");
  return (
    <div className="flex w-full flex-col">
      <IntroArtCard>
        <div className="line-clamp-2 border-l-2 border-brand pl-2 text-muted-foreground">
          {t(($) => $.intro.art.quote)}
        </div>
        <div className="mt-2 flex items-center gap-2">
          <ActorAvatar {...AUTHOR} size="sm" />
          <span className="font-medium">{AUTHOR.name}</span>
        </div>
        <p className="mt-1 line-clamp-2 pl-7">
          <span className="font-medium text-brand">@{AGENT.name}</span> {t(($) => $.intro.art.comment)}
        </p>
      </IntroArtCard>
      <IntroArtConnector />
      <IntroArtCard highlighted>
        <div className="flex items-center gap-2">
          <ActorAvatar {...AGENT} size="sm" />
          <span className="font-medium">{AGENT.name}</span>
          <span className="truncate text-muted-foreground">{t(($) => $.intro.art.edited_doc)}</span>
        </div>
        <div className="mt-1 flex items-center gap-1 pl-7 font-medium text-brand">
          <FileText className="size-3.5 shrink-0" />
          <span className="truncate">{t(($) => $.intro.art.change)}</span>
        </div>
      </IntroArtCard>
    </div>
  );
}

function HistoryArt() {
  const { t } = useT("docs");
  const versions = [
    { number: 3, by: `${AGENT.name} · ${t(($) => $.intro.art.from_comment)}`, current: true },
    { number: 2, by: `${AUTHOR.name}, Leo`, current: false },
    { number: 1, by: AUTHOR.name, current: false },
  ];
  return (
    <IntroArtCard className="mx-auto w-[85%] p-1.5 text-label">
      <div className="flex items-center gap-1.5 px-2 pt-1 pb-1.5 text-caption font-medium text-muted-foreground">
        <span className="flex-1">{t(($) => $.history.title)}</span>
        <History className="size-3.5" />
      </div>
      {versions.map((v) => (
        <div key={v.number} className={cn("rounded-md px-2 py-1.5", v.current && "bg-muted")}>
          <span className="font-medium">{t(($) => $.version_number, { number: v.number })}</span>
          {v.current && (
            <span className="ml-2 text-caption text-muted-foreground">{t(($) => $.history.current)}</span>
          )}
          <div className="truncate text-caption text-muted-foreground">{v.by}</div>
        </div>
      ))}
    </IntroArtCard>
  );
}
