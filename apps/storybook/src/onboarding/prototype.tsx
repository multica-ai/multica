import { useEffect, useRef, useState } from "react";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { Button } from "@multica/ui/components/ui/button";
import { ArrowRight, FilePen, Moon, RotateCcw, Sun } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Delivery } from "./delivery";
import { entries, examples, starts, type Device, type Entry, type Screen, type Tool } from "./examples";
import { Compose, Connect, Review, Top } from "./setup";

interface Props {
  entry: Entry;
  device?: Device;
  delay?: number;
  still?: Screen;
}

export function Prototype({ entry, device = "desktop", delay = 250, still }: Props) {
  const [screen, setScreen] = useState<Screen>(still ?? starts[entry]);
  const [tool, select] = useState<Tool | undefined>(
    still === "review" || still === "running" ? "Codex" : undefined,
  );
  const [sent, setSent] = useState(0);
  const [text, edit] = useState(still && entry === "A" ? examples[0]!.brief : "");
  const [workspace, rename] = useState("林夏的工作区");
  const [demo, setDemo] = useState(entry === "B");
  const [previous, remember] = useState<Screen>();
  const frame = useRef<HTMLDivElement>(null);
  const index = examples.findIndex((e) => e.brief === text.trim());

  useEffect(() => {
    frame.current?.scrollTo(0, 0);
    if (screen !== "running" || still || index < 0) return;
    const timeout = window.setTimeout(() => setScreen("result"), 700 + delay * 2);
    return () => window.clearTimeout(timeout);
  }, [screen, delay, still, index]);

  function connect() {
    remember(screen);
    setScreen("connect");
  }

  function preview() {
    setDemo(true);
    setScreen("result");
  }

  function leave() {
    if (!demo) edit("");
    setDemo(false);
    setScreen("compose");
  }

  const save = () => setScreen("saved");
  const back = () => setScreen("compose");
  const review = () => {
    if (!tool) remember("compose");
    setScreen(tool ? "review" : "connect");
  };
  const pending = screen === "running";
  return (
    <div
      ref={frame}
      data-product={screen}
      className="flex min-h-0 flex-1 flex-col overflow-y-auto bg-background text-foreground"
      lang="zh-CN"
    >
      <div
        key={screen === "done" ? "result" : screen}
        className="flex min-h-full flex-col motion-safe:animate-in motion-safe:fade-in motion-safe:duration-150 motion-safe:ease-ui-out"
      >
        {screen === "compose" && (
          <Compose text={text} edit={edit} tool={tool} next={review} demo={preview} change={connect} />
        )}
        {screen === "connect" && (
          <Connect
            device={device}
            initial={tool}
            draft={text || undefined}
            demo={preview}
            back={previous ? () => setScreen(previous) : undefined}
            save={text.trim() ? save : undefined}
            select={(value) => {
              select(value);
              setScreen(text.trim() ? "review" : "compose");
            }}
          />
        )}
        {screen === "review" && tool && (
          <Review
            repeat={sent > 0}
            text={text}
            tool={tool}
            workspace={workspace}
            rename={rename}
            connect={connect}
            back={back}
            save={save}
            send={() => {
              setSent(sent + 1);
              setScreen("running");
            }}
          />
        )}
        {(screen === "saved" || pending) && (
          <>
            <Top label={pending ? workspace : "私人草稿"} />
            <main className="mx-auto my-auto w-full max-w-lg px-6 pb-14">
              {pending ? (
                <MulticaIcon mode={still ? "static" : "think"} size={40} />
              ) : (
                <FilePen className="size-8 text-muted-foreground" />
              )}
              <h1 className="mt-5 text-display-sm font-semibold">
                {pending ? (tool ?? "Codex") + " 已接手任务" : "草稿已保留"}
              </h1>
              <p className="mt-2 text-body text-muted-foreground" role="status">
                {pending
                  ? index < 0
                    ? "原型只演示自定义任务的派发。要体验验收，请打开示例。"
                    : "正在准备第一稿，完成后交给你验收。"
                  : "还没有创建任务。在这次体验中，你可以随时回来继续。"}
              </p>
              <div className="my-6 rounded-xl border bg-surface p-5 text-body-lg leading-7 whitespace-pre-line wrap-anywhere">
                {text}
              </div>
              {!pending && (
                <Button onClick={review}>
                  继续设置
                  <ArrowRight />
                </Button>
              )}
              {pending && index < 0 && (
                <Button onClick={preview}>
                  查看示例交付
                  <ArrowRight />
                </Button>
              )}
            </main>
          </>
        )}
        {(screen === "result" || screen === "done") && (
          <Delivery
            number={sent}
            index={demo ? 0 : Math.max(0, index)}
            demo={demo}
            tool={tool}
            workspace={workspace}
            complete={screen === "done"}
            delay={delay}
            frozen={!!still}
            finish={() => setScreen("done")}
            leave={leave}
          />
        )}
      </div>
    </div>
  );
}

export const paths = Object.keys(entries) as Entry[];

export function Playground({
  initial,
  standalone = false,
  shot = false,
  overview,
}: {
  initial: Entry;
  standalone?: boolean;
  shot?: boolean;
  overview?: () => void;
}) {
  const [entry, setEntry] = useState(initial);
  const [device, setDevice] = useState<Device>("desktop");
  const [delay, setDelay] = useState(250);
  const [seed, reset] = useState(0);
  const [dark, setDark] = useState(false);
  return (
    <div className={cn("flex h-dvh flex-col", dark && "dark")} lang="zh-CN">
      {!shot && (
        <nav
          data-lab=""
          className="flex shrink-0 items-center gap-2 overflow-x-auto border-b bg-app-shell px-3 py-1.5 text-caption whitespace-nowrap text-muted-foreground"
        >
          {overview && (
            <Button size="sm" variant="ghost" onClick={overview}>
              返回总览
            </Button>
          )}
          <span className="mr-1">交互原型 · 全程模拟</span>
          {paths.map((key) =>
            standalone ? (
              <a
                key={key}
                href={"?s=" + key}
                aria-current={key === entry ? "page" : undefined}
                className="rounded-lg px-2 py-1.5 hover:bg-muted aria-[current=page]:bg-surface aria-[current=page]:text-foreground"
              >
                {key} · {entries[key]}
              </a>
            ) : (
              <Button
                key={key}
                variant={entry === key ? "outline" : "ghost"}
                size="sm"
                aria-pressed={key === entry}
                onClick={() => setEntry(key)}
              >
                {key} · {entries[key]}
              </Button>
            ),
          )}
          <select
            aria-label="模拟设备，切换后重来"
            title="切换设备会重新开始"
            className="ml-auto bg-transparent p-1"
            value={device}
            onChange={(e) => setDevice(e.target.value as Device)}
          >
            <option value="desktop">桌面端 · 已安装</option>
            <option value="web">网页端</option>
            <option value="missing">桌面端 · 未安装</option>
          </select>
          <select
            aria-label="模拟请求延迟"
            className="bg-transparent p-1"
            value={delay}
            onChange={(e) => setDelay(Number(e.target.value))}
          >
            {[0, 250, 600].map((ms) => (
              <option value={ms} key={ms}>
                延迟 {ms} ms
              </option>
            ))}
          </select>
          {standalone && (
            <Button size="icon-sm" variant="ghost" aria-label="切换主题" onClick={() => setDark(!dark)}>
              {dark ? <Sun /> : <Moon />}
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={() => reset(seed + 1)}>
            <RotateCcw />
            重来
          </Button>
        </nav>
      )}
      <Prototype key={entry + device + seed} entry={entry} device={device} delay={delay} />
    </div>
  );
}
