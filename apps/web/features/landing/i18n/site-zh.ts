import type { LandingDict } from "./types";
import { zhDemoCopy } from "./demo-zh";

export const zhSiteCopy: Pick<LandingDict, "site" | "home" | "demo" | "meta"> = {
  demo: zhDemoCopy,
  meta: {
    home: {
      title: "Multica — 研发团队的 Agent 工作台",
      description:
        "面向研发团队的 Agent 工作台。将 Antigravity、Claude Code、Codex 等 Coding Agent 接入同一张共享看板，后台持续跑开发、Review 与定时巡检，人工把关每一次交付。",
      ogTitle: "Multica — 研发团队的 Agent 工作台",
      ogDescription: "把团队和现有的 Coding Agent 放进同一张共享看板，支持云端与自部署。",
    },
    about: {
      title: "关于我们",
      description: "了解 Multica（Multiplexed Information and Computing Agent）：源码可用、面向研发团队的 Agent 工作台。",
      ogTitle: "关于 Multica",
      ogDescription: "Multica 背后的故事，以及我们为什么要打造研发团队的 Agent 工作台。",
    },
    changelog: {
      title: "更新日志",
      description: "看看 Multica 有什么新变化：最新功能、改进和修复。",
      ogTitle: "更新日志 | Multica",
      ogDescription: "Multica 的最新更新和版本发布。",
    },
    contactSales: {
      title: "联系销售",
      description: "和 Multica 团队聊聊，如何把你们的研发团队与现有 Coding Agent 接入同一个工作台。",
      ogTitle: "联系销售 — Multica",
      ogDescription: "介绍一下你的团队，我们会在三个工作日内回复。",
    },
    download: {
      title: "下载 Multica",
      description: "下载适用于 macOS、Windows 或 Linux 的 Multica，或在服务器和远程开发机上安装 CLI。",
      ogTitle: "下载 Multica",
      ogDescription: "获取自带守护进程的 Multica 桌面应用，或在服务器和远程开发机上安装 CLI。",
    },
    licensing: {
      title: "许可协议",
      description: "什么时候可以免费使用 Multica，什么时候需要商业许可，用常见场景讲清楚。",
      ogTitle: "许可协议 — Multica",
      ogDescription: "在组织内部自托管免费。把 Multica 作为托管服务提供给他人，需要商业许可。",
    },
    pricing: {
      title: "定价",
      description: "小团队免费，Pro 和 Business 按成员计费，Scale 不数人头固定月费，Enterprise 满足安全和私有化部署需求。所有套餐的智能体都不限数量。",
      ogTitle: "定价 — Multica",
      ogDescription: "按团队成员付费，智能体随便用。",
    },
    privacy: {
      title: "隐私政策",
      description: "Multica 如何在 multica.ai 和 Multica Cloud 上收集、使用和保护个人信息。",
      ogTitle: "隐私政策 — Multica",
      ogDescription: "Multica 如何收集、使用和保护个人信息。",
    },
    terms: {
      title: "服务条款",
      description: "使用 multica.ai 上托管的 Multica 服务所适用的条款。",
      ogTitle: "服务条款 — Multica",
      ogDescription: "使用托管的 Multica 服务所适用的条款。",
    },
  },
  site: {
    nav: {
      product: "产品",
      solutions: "解决方案",
      resources: "资源",
      customers: "客户",
      pricing: "价格",
      documentation: "文档",
      changelog: "更新日志",
      useCases: "案例",
      blog: "博客",
      download: "下载",
      company: "公司",
      about: "关于我们",
      careers: "加入我们",
      press: "媒体与品牌",
      contactSales: "联系销售",
      trust: "信任与合规",
      security: "安全",
      licensing: "许可协议",
      privacy: "隐私政策",
      terms: "服务条款",
    },
    header: {
      home: "Multica 首页",
      navigation: "主导航",
      docs: "文档",
      menu: "菜单",
      githubStars: "GitHub，{count} 颗星",
      logIn: "登录",
      getStarted: "开始使用",
      dashboard: "进入工作台",
    },
    footer: {
      tagline: "研发团队的 Agent 工作台。",
      navigation: "页脚导航",
      language: "语言",
      copyright: "© {year} Multica. 保留所有权利。",
      starTurns: "大家已经把这颗星吹转了 {count} 圈",
    },
    localeSuggestion: {
      message: "Multica 提供中文版。",
      action: "切换到中文",
      dismiss: "关闭",
    },
    cta: {
      title: "今天就让第一个智能体开工",
      lead: "接入你已经在用的智能体，给它指派第一个任务。",
      getStarted: "开始使用",
      bookDemo: "预约演示",
    },
  },
  home: {
    hero: {
      headline: "研发团队的 Agent 工作台。",
      lead: "把团队已经在用的 Antigravity、Claude Code、Codex 等 Agent 接到同一张共享看板。常规修 Bug、PR Review 和定时巡检在后台持续运转，每一步都由人把关验收。",
      download: "下载",
      downloadFor: "下载 {os} 版",
      alsoFor: "其他版本：{platforms}",
      bookDemo: "预约演示",
      workflowGroup: "工作流",
      workflows: {
        ship: {
          label: "交付一个功能",
          short: "交付",
          description:
            "一个由工作流驱动的 Multica 项目看板：任务依次经过方案、开发、代码审查、审批和已上线，轮流交给规划智能体、编码智能体、审查智能体和一位同事",
        },
        triage: {
          label: "分诊并修复 Bug",
          short: "修 Bug",
          description:
            "一个由工作流驱动的缺陷分诊看板：自动化把报错归入待处理，任务依次经过复现、修复、回复和已解决，轮流交给分诊智能体、QA 智能体和编码智能体",
        },
        checks: {
          label: "夜间定时巡检",
          short: "巡检",
          description:
            "一个由自动化驱动的定时巡检看板：夜间巡检自动建单，任务依次经过排查、修复、审核和已合并，由研发同事在早上审批合入 PR",
        },
      },
    },
    logoWall: { title: "这些公司和高校的人在用 Multica" },
    features: {
      title: "为研发团队的 Coding Agent 而生",
      items: {
        runtimes: {
          title: "接入团队的每一台电脑与服务器",
          body: "一条命令接入笔记本或团队服务器，自动识别 Antigravity、Claude Code、Codex 等编码工具；托管云沙箱即将推出。",
          alt: "运行时页面：列出两台团队机器及其自动识别的编码工具，以及标注即将推出的 Multica Cloud",
        },
        workflows: {
          title: "工作流把每一步交接好",
          body: "给每个状态指定负责人。任务进入下一步，就自动交给这一步的智能体或同事。",
          alt: "「交付一个功能」工作流：方案交给 Lead Agent，开发交给 Backend Agent，代码审查交给 QA Agent，审批交给 Mia Chen，最后到已上线；右侧打开了开发这一步的交接设置",
        },
        chat: {
          title: "在聊天里 @ 智能体",
          body: "在 Slack、飞书、钉钉、企业微信、Telegram 或微信里都可以。智能体会读完对话、建好任务，然后开工。",
          alt: "团队聊天频道：Mia 就导出失败的问题 @ 了 Backend Agent，智能体在频道里回复，附上它新建并正在处理的 Multica 任务链接",
        },
        autopilots: {
          title: "自动化在后台持续跑定时巡检",
          body: "报错分诊、不稳定单测和依赖升级按计划在后台运行，合上电脑也不中断，早上回来直接审 PR 拍板。",
          alt: "自动化列表：五个定时计划，以及各自的智能体和下次运行时间",
        },
        skills: {
          title: "全队共享的技能",
          body: "团队做一件事的方法只要写一次，每个智能体都会照着做。",
          alt: "技能列表：团队写好的五个技能，以及用到它们的智能体",
        },
      },
    },
    agents: {
      lead: "不用学新的智能体。",
      title: "直接用你已经在用的。",
      all: "全部 31 款智能体",
    },
    updates: {
      eyebrow: "更新日志",
      title: "最近发布。",
      latest: "最新",
      more: "+{count} 项",
      all: "全部版本",
    },
  },
};
