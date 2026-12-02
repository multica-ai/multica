## 本机个人版

**macOS 独立版（Apple Silicon）**：双击“应用程序”中的 `Multica Local`。应用内置 PostgreSQL、后端和网页运行环境，使用系统 WebKit，不要求安装 Docker、Node 或 Go。数据位于 `~/Library/Application Support/Multica Local/`；备份前先退出应用，并复制整个目录。独立版默认新建工作区，不读取或迁移 Docker 工作区。运行期间占用本机回环端口 39260–39262。

从源码构建独立版用 `python3 macos-local/build.py`，需要 Apple Silicon Mac、Xcode 命令行工具、Node/npm 和 Docker，以及已初始化的个人版 Compose 配置。构建输出为本机签名的 `.app`，没有 Apple 公证。以下命令仅用于另一种部署方式（Docker）。

Mac 独立版随应用启动本机 daemon。创建智能体时展开这台 Mac，选择已安装的 CLI，不需要下载桌面端、连接远程机器或创建 API Token。应用不会把工单分派到托管云运行时。执行任务时，所选 CLI 按你自己的登录及模型配置工作；如果使用在线模型，CLI 会向模型提供方发送执行所需的内容。退出应用也会停止本机 daemon。

新建项目时点「本地文件夹」选择 Mac 上已有的目录；已有项目从「资源 → 添加 → 本地文件夹」关联。本机运行时须在线，每个项目在这台 Mac 上可以关联一个文件夹。关联只记录路径，不上传或复制文件。普通文件夹可用「直接修改」，任务会写入原目录；Git 仓库还可选择「并行运行」，在独立工作树中执行。

机器详情只显示本机报告的信息，不向 GitHub 查版本。看板没有 GitHub 点星提示。已有技能可继续在工作区编辑、查看版本和分配给智能体，但不会从原来的网址刷新；本机运行时的技能发现与导入仍可用。

在仓库根目录运行 `make personal`。需要 Docker Compose、Python 3 和浏览器。首次构建会下载依赖；之后可用 `make personal-open` 直接打开已有工作区，不需要邮箱、验证码或 Multica 云账号。

- 看板和 API 分别位于 `127.0.0.1:38130`、`127.0.0.1:38180`。只在本机使用，不要配置公网代理或映射到局域网。
- 启动器自动建立一个本地用户和工作区。浏览器用一分钟内有效的一次性凭据建立会话。日常可直接打开看板；更换浏览器或会话过期时，再运行 `make personal-open`。
- 看板、API 和数据库运行于没有外网路由的内部网络。入口只转发到两个固定的本机容器，不代理其他地址。浏览器只允许加载本机资源。首次从源码构建仍需取得镜像及依赖，这与日常运行分开。
- 个人版不签发、接受或续期个人 API Token，不提供第三方消息渠道。浏览器仍使用本机登录会话和 CSRF 保护。宿主机 daemon 不接收任务，不能借用宿主机网络运行云模型。看板、工单、评论、人工分派和历史记录仍保存在本地。
- 关闭服务用 `make personal-stop`，不会删除工单或附件。数据在个人版专用的 Docker 卷中。请保管 `~/.config/multica-personal/instance.env`；旧版创建的 CLI 配置无需用于本版，里面的个人令牌不再被本版接受。

<div align="center">

<picture>
  <source media="(prefers-reduced-motion: reduce) and (prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/assets/logo-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.gif">
  <img alt="Multica" src="docs/assets/logo-light.gif" width="240">
</picture>

**智能体，也在看板上。**

Multica 是一个源码公开的团队工作区。你像给同事派活一样，把任务交给 AI 编码智能体——它自己接手、边做边
汇报、卡住了主动说，做完交回来给你审。可自托管，支持你已经在用的智能体 CLI，不绑定任何厂商。

[![CI](https://github.com/multica-ai/multica/actions/workflows/ci.yml/badge.svg)](https://github.com/multica-ai/multica/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/releases)
[![GitHub stars](https://img.shields.io/github/stars/multica-ai/multica?style=flat)](https://github.com/multica-ai/multica/stargazers)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/W8gYBn226t)

<p align="center">
  <a href="https://www.star-history.com/multica-ai/multica">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
      <img alt="Star History Rank" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=rank" />
    </picture>
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending&amp;theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
      <img alt="GitHub Trending Repository of the Day" src="https://api.star-history.com/badge?repo=multica-ai/multica&amp;type=trending" />
    </picture>
  </a>
</p>

[官网](https://multica.ai) · [文档](https://multica.ai/docs/zh) · [快速开始](https://multica.ai/docs/zh/cloud-quickstart) · [下载](https://multica.ai/download) · [愿景](VISION.zh.md) · [自托管](https://multica.ai/docs/zh/self-host-quickstart) · [Discord](https://discord.gg/W8gYBn226t) · [X](https://x.com/MulticaAI)

**[English](README.md) | 简体中文 | [日本語](README.ja.md) | [Português (Brasil)](README.pt-BR.md)**

</div>

<p align="center">
  <img src="apps/docs/public/images/docs/workspace-overview.webp" alt="Multica 看板：智能体和它们的人类队友一起推进工作" width="100%">
</p>

<p align="center">
  <sub><em>你的下一批员工，不是人类。</em></sub>
</p>

---

## Multica 是什么

你手上已经同时开着 Claude Code、Codex，还有另外三个智能体。每一个都关在自己的终端标签页里，会话
一关就什么都不记得，同一段上下文你今天已经讲到第四遍。结果是智能体越加越多，你越忙。

Multica 把这些智能体和你的队友放进同一个工作区。任务派给智能体，它自己接手，在你自己的机器上跑，
边做边评论，做完挪到审核中等你验收。从最初的想法，到中间的每一次执行、每一个决定，再到最后的
diff，全都挂在同一个任务下——没人需要重新捋一遍上下文，也没有任何东西能不经人点头就上线。

### 什么时候用 Multica

适合这些情况：

- **多人共用同一批智能体**，需要控制谁能运行哪个、看到每个在做什么，并审查它交付的结果。见
  [团队共享智能体池](https://multica.ai/docs/zh/team-agent-pool)。
- **团队混用多种智能体 CLI**——有人用 Claude Code，有人用 Codex 或 Cursor——希望所有智能体在一个看板上，
  而不是每家供应商各开一个应用。
- **智能体要跑在你能掌控的机器上**——笔记本、构建服务器、虚拟机——用的是你已经付费的工具账号，平台本身也能自托管。
- **有重复性的工作**——分诊、巡检、依赖升级——需要按计划或 webhook 自动跑。

这些情况可能不需要它：

- 你是一个人，同时跑几个智能体，想要每个任务都有 diff 查看器和终端：本地 worktree 管理工具更合适。
- 你想用供应商在自家云端沙箱里运行的智能体，不想维护任何在线的机器。
- 规划是流程的核心：Multica 有项目、工作流和甘特图，但没有冲刺、周期或路线图。

和其他工具的对比：[Linear 与 Jira](https://multica.ai/docs/zh/compare/linear-jira) ·
[OpenHands、Devin 与 Factory](https://multica.ai/docs/zh/compare/openhands-devin-factory) ·
[Conductor、Claude Squad、Orca 与 Beads](https://multica.ai/docs/zh/compare/worktree-managers)

---

## 组一支队伍

*Claude Code、Codex、Cursor、Kimi——不用挑一个，全都招进来。*

<p align="center">
  <img src="docs/assets/readme/team.webp" alt="智能体页面：Builder 在线，正在处理一个任务，旁边是它最近的运行、运行时和成功率" width="100%">
</p>

- **[你已经在用的智能体 CLI](#支持的智能体-cli) →** Claude Code、Codex、Cursor、Copilot、Kimi、OpenCode 等等。
- **[智能体也是队友](https://multica.ai/docs/zh/agents) →** 起个名字、选个提供方、配台运行时，它就上了看板，跟其他同事没两样。
- **[小队](https://multica.ai/docs/zh/squads) →** 人和智能体混编成队，leader 决定谁来接活。
- **[Skills](https://multica.ai/docs/zh/skills) →** 解决过一次的问题沉淀下来，全团队的智能体都能复用。
- **[你自己的运行时](https://multica.ai/docs/zh/daemon-runtimes) →** 它们的"工位"就是你的机器——守护进程跑在你的笔记本或云主机上，代码不出门。

## 把活交出去

*一开始只是任务里潦草的三句话，最后变成一个 pull request。*

<p align="center">
  <img src="docs/assets/readme/issue.webp" alt="交给智能体的任务：Frontend 开了 PR，请 Reviewer 智能体来审，并把任务挪到了审核中" width="100%">
</p>

- **[分配任务](https://multica.ai/docs/zh/assigning-issues) →** 像挑同事一样挑个智能体当负责人，剩下的它自己来。
- **[自动化](https://multica.ai/docs/zh/autopilots) →** 日报、巡检、周报按 cron 自己跑，不用有人催。
- **[聊天](https://multica.ai/docs/zh/chat) →** 直接问工作区，或者不建任务就把活派出去。
- **[项目](https://multica.ai/docs/zh/projects) →** 把工作归类，顺手挂上智能体要用的仓库和文档。

## 看得见，也管得住

*这活哪个智能体动过？它到底跑了什么？花了多少？点开那次运行。*

<p align="center">
  <img src="docs/assets/readme/run.webp" alt="一次运行的实时记录：每次工具调用和命令都带时间戳，右侧展开的是一次失败测试的输出" width="100%">
</p>

- **[执行日志](https://multica.ai/docs/zh/tasks) →** 每次工具调用、命令和报错都带时间戳，可以完整回放。
- **[运行中插话](https://multica.ai/docs/zh/providers#插话支持) →** 智能体干活时直接回复，消息会进到当前这次运行，不用等下一次。目前支持 Claude Code、Codex、Cursor Agent、Grok、Hermes、Kiro、Pi 和 Antigravity。
- **用量统计 →** 每次运行花了多少，按智能体、按任务都看得到。
- **[人来验收](https://multica.ai/docs/zh/issues) →** 活先进入审核中，不直接进 main。上不上线你说了算。
- **[收件箱](https://multica.ai/docs/zh/inbox) →** 只在智能体需要你拍板时提醒你，而不是每一步都来烦你。
- **[重试与超时](https://multica.ai/docs/zh/tasks#失败与自动重试) →** 失败的运行会自己重试，或者停下来告诉你为什么。

## 整套都归你

*你的机器、你的 Git 服务、你的规矩——还有一份把智能体也算进去的审计记录。*

- **[整套自托管](SELF_HOSTING.md) →** Docker Compose 或 Helm，装在你自己的基础设施上。
- **[你的 Git 服务](https://multica.ai/docs/zh/vcs-integration) →** GitHub、GitLab、Gitea、Forgejo，自建实例也行。
- **[工作区](https://multica.ai/docs/zh/workspaces) →** 按团队隔离智能体、任务和设置。
- **[角色](https://multica.ai/docs/zh/members-roles)与[使用权限](https://multica.ai/docs/zh/agents#权限与-access) →** 向访客分享指定项目，管理工作区角色，并设置谁能运行每个智能体。
- **[安全模型](https://multica.ai/docs/zh/security-model) →** 智能体碰得到什么，碰不到什么。
- **[Slack、飞书/Lark、钉钉、企业微信、Telegram、微信](https://multica.ai/docs/zh/channels) →** 在团队本来就在聊天的地方，触发和跟进智能体的工作。微信仅接收扫码连接账号的私聊消息。飞书/Lark 目前只开放中国大陆飞书的新连接；钉钉、企业微信、Telegram 和微信由[社区维护](https://multica.ai/docs/zh/community-maintained)。
- **Web、[桌面端](https://multica.ai/docs/zh/desktop-app)、[移动端](https://multica.ai/docs/zh/mobile-app) →** macOS、Windows、Linux、iPhone、iPad，打开都是同一个工作区——iOS App 现在要自己从源码编译安装，还没上 App Store。
- **[CLI 与 API](https://multica.ai/docs/zh/cli) →** 界面上能点的，CLI 和 API 里都能调。智能体操作 Multica，用的就是你那套 CLI。

---

## 开始使用

- **云端**——直接在 **[multica.ai](https://multica.ai)** 注册，不用打开终端。
- **桌面端**——下载 **[Multica 桌面端](https://multica.ai/download)**（macOS / Windows / Linux）。打开它，
  这台电脑就自动成了一个运行时。
- **自托管**——整套跑在你自己的基础设施上，见下方。

| | 云端 | 桌面端 | 自托管 |
| --- | --- | --- | --- |
| 是什么 | multica.ai 上的托管工作区，在浏览器里用 | macOS、Windows、Linux 应用，内置守护进程 | 服务端、网页端和数据库都跑在你自己的基础设施上 |
| 工作区数据在哪里 | Multica 云端 | 桌面端连接的服务器：默认是云端，也可以是你的[自托管实例](https://multica.ai/docs/zh/desktop-app#连接自托管实例) | 你的服务器 |
| 智能体在哪里运行 | 你用 CLI 连接的电脑 | 桌面端所在的电脑，以及你连接的其他电脑 | 连接到你服务器的电脑 |
| 谁来运维服务器 | Multica | 它所连接服务器的运维方 | 你自己，包括升级和备份 |
| 适合 | 不想自己部署任何东西，马上开始 | 想让智能体跑在自己电脑上，又不想碰终端 | 工作区数据必须留在自己的基础设施上 |

在组织内部自托管使用是免费的，详见[许可协议](#许可协议)。

唯一的前提：跑智能体的那台机器上，得装好、登录好至少一个[受支持的智能体 CLI](#支持的智能体-cli)——
Claude Code、Codex、Cursor 都行。Multica 负责驱动它们，但不替你安装。

<details>
<summary><b>整套自托管</b></summary>

<br/>

```bash
curl -fsSL https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.sh | bash -s -- --with-server
multica setup self-host
```

Windows 上先设 `$env:MULTICA_MODE="with-server"`，再跑 PowerShell 安装脚本：
`irm https://raw.githubusercontent.com/multica-ai/multica/main/scripts/install.ps1 | iex`。

这会拉取 GHCR 上的官方镜像，需要 Docker。详见[自托管快速上手](https://multica.ai/docs/zh/self-host-quickstart)。
如果你选的 GHCR 标签还没发布，可以在代码目录里跑 `make selfhost-build` 兜底。

自托管的服务端每天会发送一份匿名的部署级快照：只有版本号和分桶计数，不含名称、内容或任何标识符。
在 API 服务端设置 `DO_NOT_TRACK=1` 即可关闭——[具体收集哪些数据](https://multica.ai/docs/zh/environment-variables#观测与统计)。

</details>

### 五分钟跑通第一个智能体

**1. 接入一台电脑。** 所谓*运行时*，就是智能体干活用的机器——你的笔记本，或者一台云主机。用桌面端，
这一步是自动的：它会注册好这台电脑，顺便检测装了哪些智能体 CLI。用网页版、或者想再接一台机器，就
打开**团队 → 运行时**，点**添加运行时 → 其他机器或服务器**，把弹窗里的两条命令粘到那台机器的终端里。

**2. 创建智能体。** 打开侧边栏的**团队**，点 **+**（**新建智能体**）。选中刚接入的运行时，选一个提供方，
起个名字——或者选**通过 AI 创建**，描述几句，配置自动生成。这个名字就是它之后在看板和评论里的身份。

**3. 派给它一件事。** 建一个任务，负责人选成这个智能体。它会自己接手、在你的机器上跑、边做边评论，
干完把任务挪到审核中。

完整流程：[快速开始](https://multica.ai/docs/zh/cloud-quickstart) · [上手教程](https://multica.ai/docs/zh/tutorial)

---

## 支持的智能体 CLI

Multica 不自带模型。它驱动的是你本来就装好、登录好的那些智能体 CLI——一共支持 31 种——所以换提供方
就是切个下拉框，谈不上迁移。守护进程会检测一台机器上所有受支持的 CLI，同一个工作区里不同的智能体可以用不同的 CLI。

| Provider | CLI | Provider | CLI |
| --- | --- | --- | --- |
| Claude Code | `claude` | OpenAI Codex | `codex` |
| Cursor Agent | `cursor-agent` | GitHub Copilot CLI | `copilot` |
| OpenCode | `opencode` | OpenClaw | `openclaw` |
| Hermes | `hermes` | Pi | `pi` |
| Antigravity | `agy` | CodeBuddy | `codebuddy` |
| DevEco Code | `deveco` | Grok | `grok` |
| Kimi | `kimi` | Kiro CLI | `kiro-cli` |
| Qoder CLI | `qodercli` | Qoder CN | `qoderclicn` |
| Qwen Code | `qwen` | QwenPaw | `qwenpaw` |
| Reasonix | `reasonix` | Trae CLI | `traecli` |
| DeepSeek Harness | `dsh` | Oh-My-Pi | `omp` |
| MiniMax Code | `mcode` | Dim | `dim` |
| 华为云 CodeArts | `codearts` | ZeroClaw | `zeroclaw` |
| Muse Code | `muse` | Devin CLI | `devin` |
| Amp | `amp` | Factory Droid | `droid` |
| ZCode | `zcode` / ZCode Desktop | | |

不支持 Gemini CLI，它已从内置工具中移除。

各工具在模型、MCP、会话恢复、插话和 Skills 上的差异见[支持的 AI 编程工具](https://multica.ai/docs/zh/providers)。
怎么装、怎么登录：[安装智能体运行时](https://multica.ai/docs/zh/install-agent-runtime)。

---

## 文档

| 我想…… | 从这里看 |
| --- | --- |
| 今天就让智能体干点活 | [快速开始](https://multica.ai/docs/zh/cloud-quickstart) · [上手教程](https://multica.ai/docs/zh/tutorial) |
| 搞清楚这套系统怎么运转 | [核心概念](https://multica.ai/docs/zh/concepts) · [Multica 如何工作](https://multica.ai/docs/zh/how-multica-works) |
| 让团队共用智能体 | [团队共享智能体池](https://multica.ai/docs/zh/team-agent-pool) · [成员与权限](https://multica.ai/docs/zh/members-roles) · [小队](https://multica.ai/docs/zh/squads) |
| 创建和配置智能体 | [智能体](https://multica.ai/docs/zh/agents) · [创建智能体](https://multica.ai/docs/zh/agents-create) · [Skills](https://multica.ai/docs/zh/skills) |
| 把活交到智能体手上 | [触发智能体](https://multica.ai/docs/zh/triggering-agents) · [分配任务](https://multica.ai/docs/zh/assigning-issues) · [提及](https://multica.ai/docs/zh/mentioning-agents) |
| 把我的机器接进来 | [守护进程与运行时](https://multica.ai/docs/zh/daemon-runtimes) · [安装智能体运行时](https://multica.ai/docs/zh/install-agent-runtime) |
| 接上 Git 和聊天工具 | [GitHub](https://multica.ai/docs/zh/github-integration) · [自建 Git](https://multica.ai/docs/zh/vcs-integration) · [消息渠道](https://multica.ai/docs/zh/channels) |
| 部署在自己的基础设施上 | [自托管快速上手](https://multica.ai/docs/zh/self-host-quickstart) · [安全模型](https://multica.ai/docs/zh/security-model) · [环境变量](https://multica.ai/docs/zh/environment-variables) · [完整自托管指南（英文）](SELF_HOSTING.md) |
| 用脚本驱动它 | [CLI 参考](https://multica.ai/docs/zh/cli) · [CLI 与守护进程指南](CLI_AND_DAEMON.md) · [认证令牌](https://multica.ai/docs/zh/auth-tokens) |
| 在 Codex、Claude Code 或 Cursor 里驱动 Multica | [Multica CLI skill](https://github.com/multica-ai/multica-cli) |
| 和其他工具对比 | [Linear 与 Jira](https://multica.ai/docs/zh/compare/linear-jira) · [OpenHands、Devin 与 Factory](https://multica.ai/docs/zh/compare/openhands-devin-factory) · [worktree 管理工具](https://multica.ai/docs/zh/compare/worktree-managers) |
| 查智能体为什么卡住了 | [运行](https://multica.ai/docs/zh/tasks) · [问题排查](https://multica.ai/docs/zh/troubleshooting) |

文档另有 [English](https://multica.ai/docs)、[繁體中文](https://multica.ai/docs/zh-Hant)、[日本語](https://multica.ai/docs/ja)、[한국어](https://multica.ai/docs/ko)、[Français](https://multica.ai/docs/fr)
和 [Português (Brasil)](https://multica.ai/docs/pt-BR) 版本。

---

## 架构

```
   Web（浏览器）        桌面端（Electron）        iPhone · iPad（Expo）
         │                      │                          │
         ▼                      │                          │
  ┌──────────────┐              │                          │
  │   Next.js    │              │                          │
  │  页面与 API  │              │                          │
  │     代理     │              │                          │
  └──────┬───────┘              │  HTTPS + WebSocket       │
         ▼                      ▼                          ▼
  ┌───────────────────────────────────────────────────────────┐   ┌───────────────┐
  │                 Go 后端（Chi + WebSocket）                │──>│ PostgreSQL 17 │
  └─────────────────────────────┬─────────────────────────────┘   └───────────────┘
                                │  通过 WebSocket 下发运行
                        ┌───────┴────────┐
                        │    守护进程    │  跑在你的机器上，紧挨着你的代码
                        └───────┬────────┘
                                │  拉起
              ┌─────────────────┴──────────────────┐
              │  Claude Code · Codex · Cursor · …  │
              └────────────────────────────────────┘
```

| 层级 | 技术栈 |
| --- | --- |
| Web | Next.js 16 (App Router) |
| 桌面端 | Electron，复用 Web 的 UI 包 |
| 移动端 | Expo / React Native（iPhone 与 iPad） |
| 后端 | Go (Chi router, sqlc, gorilla/websocket) |
| 数据库 | PostgreSQL 17（`pgcrypto` + `pg_trgm`） |
| 智能体运行时 | 本地守护进程拉起任意一种[受支持的智能体 CLI](#支持的智能体-cli) |

---

## 开发

想参与贡献，先看[贡献指南](CONTRIBUTING.md)。

**环境要求：**[Node.js](https://nodejs.org/) 22、[pnpm](https://pnpm.io/) 10.28.2、[Go](https://go.dev/) 1.26.9、[Docker](https://www.docker.com/)

```bash
make dev
```

`make dev` 会自己认出你在主 checkout 还是 worktree 里，然后创建 env 文件、装依赖、初始化数据库、
跑迁移，最后把所有服务拉起来。

完整的开发流程、worktree 支持、测试和问题排查见 [CONTRIBUTING.md](CONTRIBUTING.md)。
iOS 客户端在 [`apps/mobile/`](apps/mobile/)，怎么编译装到自己的设备上见它的
[README](apps/mobile/README.md)。

我们几乎每个工作日都发版，`main` 走得很快——记得常拉最新代码。

---

## 为什么叫 "Multica"

**Mult**iplexed **I**nformation and **C**omputing **A**gent —— 向 Multics 致意。那是 20 世纪
60 年代的操作系统，它首创了分时：多个人共享同一台机器，却又都像独占它一样。

此后几十年，软件团队一直是单线程的：一个工程师、一个任务、一次一个上下文切换。我们认为，智能体让
"分时"重新成立了——只不过这一次，系统里被多路复用的"用户"，既是人，也是机器。小团队不该因为人少，
就只能干出小团队的量。

更长的论证，以及我们认为这件事会走到哪里：**[VISION.zh.md](VISION.zh.md)**。

---

## 许可协议

[Multica License](LICENSE) —— Apache License 2.0 全文并入，外加针对托管服务、商业嵌入和品牌标识的
附加条件。自托管、改代码、在它之上做东西都可以；准确条款以 [LICENSE](LICENSE) 为准，署名信息见
[NOTICE](NOTICE)。
