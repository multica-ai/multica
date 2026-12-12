import { useEffect, useState } from "react";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import {
  ArrowRight,
  Check,
  ChevronRight,
  CircleCheck,
  CircleDot,
  MessageSquare,
  RotateCcw,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Artwork } from "./art";
import { examples, type Tool } from "./examples";
import { Top } from "./setup";

interface DeliveryProps {
  index: number;
  number: number;
  demo: boolean;
  complete: boolean;
  tool?: Tool;
  workspace: string;
  delay: number;
  frozen?: boolean;
  finish: () => void;
  leave: () => void;
}

export function Delivery({
  index,
  number,
  demo,
  tool,
  complete,
  workspace,
  delay,
  finish,
  leave,
  frozen,
}: DeliveryProps) {
  const [revision, setRevision] = useState(false);
  const [old, setOld] = useState(false);
  const [changing, setChanging] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const ex = examples[index]!;
  const person = demo ? "示例智能体" : tool;
  useEffect(() => {
    if (!changing) return;
    const timer = window.setTimeout(
      () => {
        setRevision(true);
        setChanging(false);
      },
      400 + delay * 2,
    );
    return () => window.clearTimeout(timer);
  }, [changing, delay]);
  const timeline = [
    { title: "你发出了任务", detail: ex.title },
    {
      title: person + (demo ? "" : " ") + "提交了" + (revision ? "修改稿" : "初稿"),
      detail: revision ? ex.edit : "交付内容保留在原任务里",
    },
    {
      title: complete ? "你已验收" : changing ? "正在修改" : "等你验收",
      detail: complete
        ? "任务已完成"
        : changing
          ? ex.edit
          : revision
            ? "可以对比初稿和修改稿"
            : "可以提出修改，再决定是否完成",
    },
  ];
  return (
    <>
      <Top label={demo ? "体验示例" : workspace} />
      <main className="mx-auto my-auto grid w-full max-w-5xl items-start gap-6 px-5 pt-6 pb-14 md:grid-cols-[minmax(220px,0.85fr)_1.75fr] md:gap-12 md:px-8">
        <section className="md:sticky md:top-10 md:pt-8">
          <h1 className="text-display-sm font-semibold">
            {complete ? (demo ? "示例任务完成了" : "任务完成了") : demo ? "试着验收这份公告" : "看看智能体的交付"}
          </h1>
          {demo && (
            <p className="mt-2 text-body leading-relaxed text-muted-foreground">
              这是一份示例。你可以让智能体改一版，不会消耗自己的额度。
            </p>
          )}
          <ol className="mt-8 hidden md:block">
            {timeline.map(({ title, detail }, i) => {
              const current = i === 2 && !complete;
              const Icon = current ? CircleDot : CircleCheck;
              return (
                <li key={i} className="relative flex gap-3 pb-7 last:pb-0">
                  {i !== 2 && <div className="absolute top-6 bottom-1 left-2 border-l" />}
                  <Icon
                    className={cn("mt-0.5 size-4 shrink-0", current ? "text-brand" : "text-muted-foreground")}
                  />
                  <div>
                    <div className={cn("text-body font-medium", current && "text-brand")}>{title}</div>
                    <p className="mt-1 text-label leading-5 text-muted-foreground">{detail}</p>
                  </div>
                </li>
              );
            })}
          </ol>
          {demo && !complete && (
            <Button variant="link" className="mt-3 px-0 text-muted-foreground md:mt-8" onClick={leave}>
              跳过示例，写自己的任务
              <ArrowRight />
            </Button>
          )}
        </section>
        <article className="min-w-0 rounded-2xl border border-surface-border bg-surface shadow-menu">
          <div className="flex items-center gap-2 border-b px-5 py-3 text-label text-muted-foreground sm:px-7">
            <span className="font-mono">{demo ? "DEMO-1" : "TASK-" + number}</span>
            <ChevronRight className="size-3.5" />
            {ex.title}
          </div>
          <div className="space-y-6 px-5 py-5 sm:px-7 sm:py-6">
            <div className="flex gap-3">
              <ActorAvatar initials="林" name="林夏" size="md" />
              <div className="min-w-0">
                <h2 className="text-body leading-6 font-medium">你</h2>
                <p className="mt-1 text-body leading-6 whitespace-pre-line text-muted-foreground">{ex.brief}</p>
              </div>
            </div>
            <div className="flex gap-3">
              <MulticaIcon shape="circle" size={24} mode={changing ? "think" : "static"} />
              <div className="min-w-0 flex-1">
                <div className="mb-3 flex flex-wrap items-center gap-2 text-body leading-6 font-medium">
                  {person}
                  <span className="text-caption font-normal text-muted-foreground">
                    {revision && !old ? "修改稿" : "初稿"}
                  </span>
                  {revision && (
                    <Button variant="ghost" size="xs" className="ml-auto" onClick={() => setOld(!old)}>
                      {old ? "查看修改稿" : "对比初稿"}
                    </Button>
                  )}
                </div>
                <Artwork index={index} delay={frozen ? 0 : delay * 2} />
                <h2 className="mt-4 text-title font-semibold">{ex.delivery}</h2>
                <p className="mt-1.5 min-h-14 text-body-lg leading-7 whitespace-pre-line" aria-live="polite">
                  {revision && !old ? ex.revision : ex.body}
                </p>
                <Collapsible open={expanded} onOpenChange={setExpanded} className="mt-4">
                  <CollapsibleTrigger
                    render={<Button size="xs" variant="ghost" className="-ml-1.5 text-muted-foreground" />}
                  >
                    <ChevronRight
                      className={cn(
                        "transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                        expanded && "rotate-90",
                      )}
                    />
                    {demo ? "示例讨论" : "模拟讨论"} · {ex.notes.length} 条
                  </CollapsibleTrigger>
                  <CollapsibleContent>
                    <div className="mt-4 space-y-5 border-l pl-4">
                      {ex.notes.map((note, i) => (
                        <div key={note}>
                          <p className="text-label font-medium">{i % 2 ? person : "你"}</p>
                          <p className="my-2 text-body leading-6 text-muted-foreground">{note}</p>
                          {i === 0 && <Artwork index={index} delay={delay * 3} />}
                        </div>
                      ))}
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              </div>
            </div>
          </div>
          <footer className="flex flex-wrap items-center justify-end gap-2 border-t px-5 py-4 sm:px-7">
            {complete ? (
              <>
                <span className="mr-auto flex items-center gap-2 text-label text-muted-foreground">
                  <CircleCheck className="size-4 text-success" />
                  已完成
                </span>
                <Button onClick={leave}>
                  {demo ? "写自己的任务" : "再写一个任务"}
                  <ArrowRight />
                </Button>
              </>
            ) : (
              <>
                {!revision && (
                  <Button variant="outline" onClick={() => setChanging(true)} disabled={changing}>
                    <MessageSquare />
                    {changing ? "修改中…" : ["请缩到 40 字", "先列待认领项", "补问纸笔体验"][index]}
                  </Button>
                )}
                {revision && old && (
                  <Button variant="ghost" onClick={() => setOld(false)}>
                    <RotateCcw />
                    回到修改稿
                  </Button>
                )}
                <Button onClick={finish} disabled={changing || old}>
                  <Check />
                  验收并完成
                </Button>
              </>
            )}
          </footer>
        </article>
      </main>
    </>
  );
}
