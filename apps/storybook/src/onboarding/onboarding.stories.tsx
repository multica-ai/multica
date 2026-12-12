import { useEffect, useRef, useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "@multica/ui/components/ui/button";
import { entries, starts, type Device, type Entry, type Screen } from "./examples";
import { paths, Playground, Prototype } from "./prototype";

const meta = {
  title: "Onboarding",
  id: "onboarding",
  parameters: { layout: "fullscreen" },
} satisfies Meta;
export default meta;
type Story = StoryObj<typeof meta>;

function Tile({ entry, still, device, label }: { entry: Entry; still: Screen; device?: Device; label: string }) {
  const box = useRef<HTMLDivElement>(null);
  const [scale, resize] = useState(0.3);
  useEffect(() => {
    const el = box.current!;
    const ro = new ResizeObserver(([r]) => resize(r!.contentRect.width / 1120));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return (
    <section>
      <h2 className="mb-3 text-body-lg font-medium">{label}</h2>
      <div ref={box} className="aspect-[1120/720] overflow-hidden rounded-xl border shadow-surface" inert>
        <div
          className="flex h-[720px] w-[1120px] origin-top-left flex-col"
          style={{ transform: "scale(" + scale + ")" }}
        >
          <Prototype entry={entry} still={still} device={device} />
        </div>
      </div>
    </section>
  );
}

function Compare() {
  const [selected, select] = useState<Entry>();
  if (selected) return <Playground initial={selected} overview={() => select(undefined)} />;
  return (
    <main className="mx-auto max-w-[1680px] p-8" lang="zh-CN">
      <h1 className="text-display-sm font-semibold">第一次打开 Multica</h1>
      <p className="mt-2 text-body text-muted-foreground">三个起点，同一份更新公告。连接、派发与交付均为模拟。</p>
      <div className="mt-10 grid gap-6 lg:grid-cols-3">
        {paths.map((key) => (
          <div key={key}>
            <Tile entry={key} still={starts[key]} label={key + " · " + entries[key]} />
            <Button className="mt-4" variant="outline" onClick={() => select(key)}>
              体验 {key}
            </Button>
          </div>
        ))}
      </div>
    </main>
  );
}

export const Overview: Story = { render: () => <Compare /> };
export const Task: Story = { name: "A · Try it · Task", render: () => <Playground initial="A" /> };
export const Sample: Story = { name: "B · Try it · Sample", render: () => <Playground initial="B" /> };
export const Tools: Story = { name: "C · Try it · Tools", render: () => <Playground initial="C" /> };

export const AllStates: Story = {
  name: "All states",
  render: () => (
    <div className="grid gap-7 p-8 lg:grid-cols-2" lang="zh-CN">
      <Tile entry="A" still="compose" label="任务草稿" />
      <Tile entry="A" still="review" label="确认派发" />
      <Tile entry="C" still="connect" label="已有工具" />
      <Tile entry="C" still="connect" device="missing" label="未安装" />
      <Tile entry="C" still="connect" device="web" label="网页端" />
      <Tile entry="A" still="saved" label="暂存" />
      <Tile entry="A" still="running" label="执行中" />
      <Tile entry="B" still="result" label="验收示例" />
      <Tile entry="B" still="done" label="示例完成" />
    </div>
  ),
};
