import { FilePen, ListChecks, MessagesSquare } from "@multica/ui/icons";

export const examples = [
  {
    icon: FilePen,
    title: "写一段更新公告",
    brief:
      "把这周的两个改动写成一段给用户看的更新公告，80 字以内。\n离线也能写笔记了，联网后自动同步。现在还可以批量导出 PDF。",
    delivery: "笔记可以离线写了",
    body: "坐地铁没信号，也能继续写笔记。恢复联网后，改动会自动同步。想把几篇笔记发给同事？选中它们，一次就能全部导出为 PDF。",
    edit: "压到 40 字以内，保留两个功能。",
    revision: "没网也能写笔记，联网后自动同步。现在还可以批量导出 PDF。",
    notes: [
      "这次更新给已经在用笔记的用户看。第一句写清楚人在哪个场景里会用到它，别用版本号开头。一个在地铁里写到一半的例子就够了。",
      "同步是自动的，用户不用手动点按钮。不要写成离线时也能和同事一起改同一份笔记，这次还没做多人离线编辑。",
      "批量导出保留每篇笔记的原始标题。一篇笔记生成一个 PDF 文件，不会把所有笔记合并成一个长文档。公告不用讲文件名规则。",
      "这张插图留给站内的更新记录。推送里只放文字，前两行就要能看出这次发布和自己有什么关系。",
    ],
  },
  {
    icon: ListChecks,
    title: "整理会议待办",
    brief:
      "把周会记录整理成待办，标明负责人和时间。\n周三前小雨定首页文案，周四林夏给出设计稿。下周一发布，发布负责人还没定。",
    delivery: "首页发布前的三件事",
    body: "周三前，小雨确认首页文案。周四，林夏提交首页设计稿。下周一发布，团队还需要指定发布负责人。",
    edit: "把缺负责人的事放在最上面。",
    revision: "待认领 · 下周一发布首页\n小雨 · 周三前确认文案\n林夏 · 周四交付设计稿",
    notes: [
      "周会上只明确了两位负责人。上线前还要有人最后看一遍文案和设计是否一致，这项工作可以请发布负责人一起接手，先等认领。",
      "不要默认让设计师发布。周四交付的设计稿是最后一个有明确负责人的节点，下周一发布这个时间不能漏掉。",
    ],
  },
  {
    icon: MessagesSquare,
    title: "准备访谈问题",
    brief: "想了解大家为什么从纸笔换到电子笔记。给我三个访谈问题，从最近一次做笔记的经历问起。",
    delivery: "从最近一篇笔记聊起",
    body: "你上次做笔记时在哪里，记了什么？当时为什么选了那种工具？后来你怎么找到并用上了这篇笔记？",
    edit: "最后一问改成对比纸笔。",
    revision: "你最近一次记了什么？当时为什么用这个工具？如果改用纸笔，哪个环节会最不一样？",
    notes: [
      "先让对方回忆真实场景。可能是路上突然冒出的想法，也可能是在会议里记一件必须跟进的事。等对方说完，再追问选工具的原因。",
      "避免问电子笔记是不是更方便，给仍在同时用两种工具的人留出空间。最好能跟着一张具体的笔记，从记录一直说到后来取用。",
    ],
  },
];

export const tools = ["Codex", "Claude Code"] as const;
export type Tool = (typeof tools)[number];
export type Entry = "A" | "B" | "C";
export type Screen = "compose" | "connect" | "review" | "running" | "result" | "saved" | "done";
export type Device = "desktop" | "web" | "missing";
export const entries = { A: "先交任务", B: "先验收示例", C: "先选工具" };
export const starts: Record<Entry, Screen> = { A: "compose", B: "result", C: "connect" };
