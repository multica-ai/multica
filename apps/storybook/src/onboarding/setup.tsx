import { useState } from "react";
import { MulticaWordmark } from "@multica/ui/components/common/multica-wordmark";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  ChevronRight,
  CodeXml,
  FilePen,
  Laptop,
  Lock,
  Monitor,
  PenLine,
  Play,
  SquareTerminal,
} from "@multica/ui/icons";

import { Handoff, Print } from "./art";
import { examples, tools, type Device, type Tool } from "./examples";

export function Top({ back, demo, label }: { back?: () => void; demo?: () => void; label?: string }) {
  return (
    <header className="flex min-h-18 shrink-0 items-center gap-4 px-5 sm:px-9">
      <MulticaWordmark className="h-6" />
      {label && (
        <span className="max-w-[55%] truncate border-l pl-4 text-label text-muted-foreground">{label}</span>
      )}
      {demo && (
        <Button variant="ghost" onClick={demo} className="ml-auto text-muted-foreground">
          <Play className="size-4" />
          体验示例
        </Button>
      )}
      {back && (
        <Button variant="ghost" onClick={back} className="ml-auto text-muted-foreground">
          <ArrowLeft />
          返回
        </Button>
      )}
    </header>
  );
}

interface DraftProps {
  text: string;
  edit: (text: string) => void;
  tool?: Tool;
  next: () => void;
  demo: () => void;
  change: () => void;
}

export function Compose({ text, edit, tool, next, demo, change }: DraftProps) {
  return (
    <>
      <Top demo={demo} />
      <main className="mx-auto my-auto w-full max-w-2xl px-5 pt-6 pb-20">
        <Handoff />
        <h1 className="mt-5 text-center text-display-sm font-semibold sm:text-display">想把哪件事交给智能体？</h1>
        <p className="mt-3 text-center text-body-lg text-muted-foreground">
          写下你想要的结果。进展和交付都会留在这条任务里。
        </p>
        <div className="mt-8 rounded-2xl border border-surface-border bg-surface shadow-menu focus-within:border-ring">
          <Textarea
            aria-label="任务草稿"
            placeholder="写下任务，也可以从下面的例子开始…"
            value={text}
            className="min-h-28 resize-none border-0 bg-transparent p-5 text-body-lg leading-7 shadow-none focus-visible:ring-0 md:text-body-lg dark:bg-transparent"
            onChange={(e) => edit(e.target.value)}
          />
          <div className="flex items-center justify-between gap-2 px-3 pb-3">
            {tool ? (
              <Button variant="ghost" size="sm" onClick={change}>
                <Laptop />
                {tool}
                <ChevronRight />
              </Button>
            ) : (
              <span className="flex items-center gap-1.5 pl-2 text-label text-muted-foreground">
                <Lock className="size-3.5" />
                私人草稿
              </span>
            )}
            <Button onClick={next} disabled={!text.trim()} size="lg">
              {tool ? "预览任务" : "继续"} <ArrowRight data-icon="inline-end" />
            </Button>
          </div>
        </div>
        <div className="mt-4 flex flex-wrap justify-center gap-x-2 gap-y-1">
          {examples.map(({ icon: Icon, title, brief }) => (
            <Button
              key={title}
              size="sm"
              variant="ghost"
              onClick={() => edit(brief)}
              className={text === brief ? "text-brand" : "text-muted-foreground"}
            >
              <Icon />
              {title}
            </Button>
          ))}
        </div>
      </main>
    </>
  );
}

interface ConnectProps {
  device: Device;
  initial?: Tool;
  draft?: string;
  back?: () => void;
  save?: () => void;
  select: (tool: Tool) => void;
  demo: () => void;
}

export function Connect({ device, initial, draft, select, back, save, demo }: ConnectProps) {
  const [tool, setTool] = useState<Tool>(initial ?? "Codex");
  const [state, setState] = useState<Device | "opening" | "install">(initial ? "desktop" : device);
  return (
    <div className="flex flex-1 p-3">
      <aside className="dark relative hidden w-2/5 max-w-lg shrink-0 flex-col overflow-hidden rounded-2xl bg-background p-8 text-foreground md:flex">
        <MulticaWordmark className="h-7 self-start" />
        <div className="absolute inset-0 flex items-center">
          <Print />
        </div>
        <div className="mt-auto flex items-center gap-2 text-label text-muted-foreground">
          <Monitor className="size-4" />
          {state === "web" || state === "opening" ? "Multica 网页端" : "Multica 桌面端"}
        </div>
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <div className="flex min-h-12 items-center justify-between px-2 sm:px-6">
          <MulticaWordmark className="h-5 md:hidden" />
          {back && (
            <Button variant="ghost" onClick={back}>
              <ArrowLeft />
              返回
            </Button>
          )}
        </div>
        <main className="mx-auto my-auto w-full max-w-md px-3 py-6 sm:px-6">
          {draft && (
            <div className="mb-6 flex items-center gap-2 border-b pb-4 text-label text-muted-foreground">
              <FilePen className="size-4 shrink-0" />
              <span className="truncate">{draft}</span>
            </div>
          )}
          {state === "desktop" ? (
            <>
              <h1 className="text-display-sm font-semibold">用哪个工具开始？</h1>
              <p className="mt-2 text-body-lg leading-relaxed text-muted-foreground">
                {device === "missing"
                  ? "Codex 已安装。选好工具后再确认任务。"
                  : "智能体会用你已登录的账号，在这台 Mac 上执行任务。"}
              </p>
              <div className="my-7 divide-y divide-border rounded-xl border border-surface-border bg-surface">
                {tools.slice(0, device === "missing" ? 1 : 2).map((item, i) => {
                  const Icon = i ? CodeXml : SquareTerminal;
                  return (
                    <Button
                      key={item}
                      variant="ghost"
                      aria-pressed={tool === item}
                      onClick={() => setTool(item)}
                      className="h-auto w-full justify-start gap-4 rounded-none p-4 aria-pressed:bg-muted/60 first:rounded-t-xl last:rounded-b-xl"
                    >
                      <Icon className="size-6" />
                      <span className="flex flex-col items-start gap-1 text-body-lg">
                        {item}
                        <span className="text-label font-normal text-muted-foreground">已登录</span>
                      </span>
                      {item === tool && <Check className="ml-auto text-brand" />}
                    </Button>
                  );
                })}
              </div>
              <div className="mb-4 flex items-center gap-2 text-label text-muted-foreground">
                <Laptop className="size-4" />
                林夏的 MacBook Pro
              </div>
              <Button size="lg" className="w-full" onClick={() => select(tool)}>
                使用 {tool} <ArrowRight />
              </Button>
            </>
          ) : (
            <>
              <h1 className="text-display-sm font-semibold">
                {
                  {
                    web: "连接一台电脑",
                    opening: "在桌面端接着做",
                    missing: "这台 Mac 还缺一个工具",
                    install: "登录 Codex",
                  }[state]
                }
              </h1>
              <p className="mt-3 mb-6 text-body-lg leading-relaxed text-muted-foreground">
                {
                  {
                    web:
                      "在桌面端登录同一个账号，就能使用电脑上的 AI 工具。" +
                      (draft ? "你的草稿会一起带过去。" : ""),
                    opening: "在桌面端确认账号后，选择一款已登录的工具。任务还没有发出。",
                    missing: "智能体需要一款能在本机运行的 AI 工具。安装 Codex 后，登录你自己的账号。",
                    install: "请在浏览器里完成登录，然后回来检测。连接工具不会自动派发任务。",
                  }[state]
                }
              </p>
              <Button
                className="w-full"
                size="lg"
                onClick={() =>
                  setState(
                    ({ web: "opening", opening: "desktop", missing: "install", install: "desktop" } as const)[
                      state
                    ],
                  )
                }
              >
                {
                  {
                    web: "打开桌面端",
                    opening: "模拟已打开桌面端",
                    missing: "安装 Codex",
                    install: "模拟登录并重新检测",
                  }[state]
                }
                <ArrowRight />
              </Button>
            </>
          )}
          <Button variant="ghost" className="mt-2 w-full text-muted-foreground" onClick={save ?? demo}>
            {save ? "保存草稿，稍后连接" : "先体验示例"}
          </Button>
        </main>
      </div>
    </div>
  );
}

interface ReviewProps {
  text: string;
  workspace: string;
  rename: (name: string) => void;
  repeat: boolean;
  tool: Tool;
  back: () => void;
  connect: () => void;
  send: () => void;
  save: () => void;
}

export function Review({ text, workspace, rename, repeat, tool, back, connect, send, save }: ReviewProps) {
  const [editing, setEditing] = useState(!workspace.trim());
  return (
    <>
      <Top back={back} />
      <main className="mx-auto my-auto w-full max-w-xl px-5 pt-6 pb-20">
        <h1 className="text-display-sm font-semibold">{repeat ? "确认任务" : "确认第一项任务"}</h1>
        <div className="my-6 rounded-xl border border-surface-border bg-surface px-5 shadow-surface">
          <div className="border-b py-5">
            <div className="mb-2 flex items-center justify-between gap-2 text-label text-muted-foreground">
              <span className="flex items-center gap-2">
                <FilePen className="size-4" />
                任务内容
              </span>
              <Button size="xs" variant="ghost" onClick={back}>
                <PenLine />
                编辑
              </Button>
            </div>
            <p className="text-body-lg leading-7 whitespace-pre-wrap wrap-anywhere">{text}</p>
          </div>
          <div className="flex min-h-15 items-center justify-between gap-3 border-b">
            <span className="shrink-0 text-body text-muted-foreground">{repeat ? "工作区" : "新工作区"}</span>
            {repeat ? (
              <span className="truncate text-label">{workspace}</span>
            ) : editing ? (
              <Input
                aria-label="工作区名称"
                maxLength={32}
                value={workspace}
                onChange={(e) => rename(e.target.value)}
                onBlur={() => setEditing(!workspace.trim())}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing) e.currentTarget.blur();
                }}
                autoFocus
              />
            ) : (
              <Button variant="ghost" size="sm" className="min-w-0" onClick={() => setEditing(true)}>
                <span className="truncate">{workspace}</span>
                <PenLine />
              </Button>
            )}
          </div>
          <div className="flex min-h-15 items-center justify-between gap-2">
            <span className="shrink-0 text-body text-muted-foreground">执行工具</span>
            <Button variant="ghost" size="sm" onClick={connect}>
              <Laptop />
              {tool} · 这台 Mac
              <ChevronRight />
            </Button>
          </div>
        </div>
        <p className="mb-5 text-label leading-relaxed text-muted-foreground">
          {repeat
            ? "确认后在此工作区派发任务。"
            : "确认后会创建工作区和任务。智能体使用你已登录的账号，结果交给你验收。"}
        </p>
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="ghost" onClick={save}>
            保存草稿
          </Button>
          <Button disabled={!workspace.trim()} onClick={send}>
            创建并派发
            <ArrowRight />
          </Button>
        </div>
      </main>
    </>
  );
}
