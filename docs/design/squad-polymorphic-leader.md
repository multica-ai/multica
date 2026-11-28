# 小队负责人多态（人 / 智能体队长）与组织语义 · 产品技术设计方案

> 状态：v1 待评审
> 日期：2026-11-28
> 关联：`docs/design/project-agent-membership.md`（项目智能体成员制，责任链模型同源）；`server/migrations/084_squad.up.sql`（小队现有模型）

---

## 0. 结论先行

| # | 改动 | 层 |
| --- | --- | --- |
| 1 | **小队负责人多态**：`leader_type` 支持 `agent` / `member`，智能体队长行为零变化，人的队长走「通知 + 人工派活」路径 | 迁移 + 调度链 + API + UI |
| 2 | **统一负责人解析**：所有调度链路先经 `ResolveSquadLeader` 解析为 agent / human / unavailable 三态再分支，禁止散落直查 `squad.leader_id` 后默认当 agent 用 | 服务层抽象 |
| 3 | **人的队长不产生 agent run**：任务、评论、失败回收等一律转为收件箱通知，由人决策派活 | 调度链 |
| 4 | **Autopilot 与人的队长互斥**：创建/更新时校验拒绝；运行期队长切换为人 → 沿用解绑先例自动暂停（`pause_reason='squad_leader_not_runnable'`）+ 通知创建者 | autopilot 校验 + 暂停 |
| 5 | **归档转移语义适配**：人的队长的小队归档时，issue 转给负责人（直接 member 指派）；指向该队的 autopilot 逐条暂停并通知创建者，不再改写为 leader agent | 归档事务 |
| 6 | **队长离场保护**：移除工作区成员时，若其负责小队未换帅则阻断并列出小队清单（对齐现有「先换队长再移除」保护） | 成员移除链 |
| 7 | **概念分层**：小队 = 组织级团队（人 / 智能体混编、负责人多态）；项目组 = 项目级协作（项目 lead 已多态 + 姊妹方案的显式智能体成员制） | 产品概念 + 文档 |
| 8 | **人的队长的拆解与规划 GUI**：拆解面板（主任务 → 子任务批量创建 + 逐行派活）+ 小队规划视图（主子任务树 / 待派活队列 / 依赖标注），复用现有 sub-issue 基础设施 | 前端为主 + 1 个聚合端点 |

**不做什么**：不给人的队长做静默自动派活（P3 再议 dispatcher）；不引入副队长/代理链；不在 P1 做组织树；不合并团队与项目组两个概念。

---

## 1. 背景与目标

### 1.1 现状

小队（Squad）是可被 @ 提及、可被指派 issue 的协作单元（migration 084）：

- 成员已是多态：`squad_member.member_type ∈ ('agent','member')`，人可入队、可设角色；
- **负责人只能是智能体**：`squad.leader_id` 外键指向 `agent(id)`；
- 队长是调度中枢：issue 指给小队 → 解析队长 agent → 运行时就绪检查 → 创建队长 run；接力（leader/direct 模式）、失败回收、Autopilot 解析、简报注入、归档转移全部以队长 agent 为终点。

项目（Project）侧已有可参照的先例：`project.lead_type/lead_id` 支持 `member`/`agent`（migration 034）；项目级智能体准入由姊妹方案《项目智能体成员制》以显式名单 + 责任链承接。

### 1.2 问题

1. 企业语义缺口：组织里的部门 / 职能团队负责人通常是**人**，而 Multica 小队强制智能体队长，无法表达「由经理负责、若干智能体 + 若干同事组成的技术部」这类组织单元。
2. 队长强迫症：想把团队交给人的用户被迫造一个「挂名智能体」当队长，调度语义失真（挂名 agent 需要绑定运行时才能真正接活）。
3. 概念混用：用户开始用小队承载组织架构，用项目承载项目组，但两者边界、能力差异没有设计过。

### 1.3 目标

- G1 队长可以是人也可以是智能体，智能体队长路径行为零回归。
- G2 人的队长的核心闭环可用：接通知 → 看队情 → 派活（指派成员或自己接）→ 跟踪。
- G3 小队承载组织语义的最小集：混编成员 + 角色 + 多态负责人（层级树留 P2）。
- G4 与项目组概念清晰分层，产品文案与文档同步。

### 1.4 非目标

- 不做组织树 / 汇报线（P2）。
- 不做人的队长的自动派活（dispatcher，P3 开放问题）。
- 不做自由画布式依赖图编辑器（规划视图以主子任务树 + 依赖标注承载，见 3.2 F9）。
- 不改 direct 接力在智能体成员间的现有行为。
- 不动项目 / 项目组的现有权限模型（姊妹方案负责）。

---

## 2. 概念模型

```
工作区
├─ 团队 (Squad)                ← 组织级语义：部门 / 职能团队 / 虚拟小组
│   ├─ 负责人 leader           ← 多态：人（member）或 智能体（agent）【本次】
│   ├─ 成员 members + 角色     ← 人 + 智能体（现有）
│   └─ 上级团队 parent_squad   ← 组织树【P2】
└─ 项目 (Project)              ← 项目级语义：项目组
    ├─ 负责人 lead             ← 已多态（现有）
    └─ 成员                    ← 人成员（现有）+ 显式智能体名单（姊妹方案）
```

职责边界：

| 问题 | 团队回答 | 项目组回答 |
| --- | --- | --- |
| 谁属于这个组织、谁负责 | ✔ | — |
| 活来了谁接、怎么接力 | ✔（指派给队 → 负责人分派） | — |
| 这个项目上有哪些人 / 智能体协作 | — | ✔ |
| issue 归哪里 | 队是执行主体 | 项目是工作容器 |

指派模型不变：`issue.assignee_type ∈ ('member','agent','squad')`。团队是唯一的「组」执行主体，项目组不成为指派目标。

---

## 3. 产品方案

### 3.1 用户故事

| # | 角色 | 故事 |
| --- | --- | --- |
| U1 | 经理（人） | 我创建「后端团队」，把自己设为负责人，拉入 3 个智能体和 2 个同事；别人把 issue 指给团队时我收到通知，我决定派给哪个智能体或自己接。 |
| U2 | 经理（人） | 我休假前把负责人换给团队里的值班智能体；此前因换人而暂停的自动化在页面上显示「负责人已可运行」，我逐条（或批量）一键恢复，无需重新配置。 |
| U3 | 团队成员（智能体） | 我干完活，回复回到负责人；负责人是人时我不再唤醒 run，人收到通知。 |
| U4 | 工作区管理员 | 移除某成员时，系统提示其负责的 2 个小队需先换帅，我逐个处理后再移除。 |
| U5 | 自动化配置者 | 我把 autopilot 指向团队时，人的队长的团队被明确拒绝并说明原因；队长中途换人时 autopilot 自动暂停并通知我。 |
| U6 | 经理（人） | 收到「MUL-123 待派活」通知后，我打开拆解面板，把主任务按维度拆成 6 个子任务（支持多行粘贴批量起草，也可让智能体先起草我来确认），逐行指定成员和阶段，保存后各子任务立刻进入各自的执行流程。 |
| U7 | 经理（人） | 在小队规划视图里，我按负责人人 / 智能体分组看全队主子任务树和阻塞关系，谁 overload 一眼可见，拖拽调整顺序和批量改派都在同一屏完成。 |

### 3.2 核心流程

**F1 设置人的队长**（创建 / 换帅）
- 负责人选择器分「成员」「智能体」两组（复用添加成员弹窗模式）。
- 选人：校验其为活跃非 guest 工作区成员；自动加入小队成员（role=leader），与现有智能体换帅 auto-add 一致。
- 换帅出智能体队长时：暂停该队全部活跃 autopilot（`squad_leader_not_runnable`）并通知 autopilot 创建者；换入智能体队长时：若运行时未绑定同样暂停（现有行为），已绑定不自动恢复（保持显式恢复语义，见 3.4）。

**F2 任务派给人的队长的小队**
- 触发（分配 / 状态 / 评论 / 快捷动作）→ 不创建任何 agent run。
- 通知负责人：「团队『后端团队』有新工作：MUL-123《标题》」，附「去派活」入口。
- issue 持续挂在队上（assignee 不变），队详情页显示「待负责人派活」状态，直到负责人分派：
  - 指派给成员智能体 → 创建该 agent 的直接指派（走现有 agent 指派路径）；
  - 指派给成员（人）→ 现有 member 指派路径；
  - 自己接 → issue 直接改为负责人自己的 member 指派。
- 派活请求通知（`squad_dispatch_requested`）始终投递、不可静音（对齐 `app_action_requested` 的先例语义：队停滞直到负责人处理）；重复触发以 (队, issue) 合并刷新同一条，不产生第二条；评论 / 状态等跟进通知走可静音的既有分组。

**F3 接力（handoff）**
- 智能体队长：leader / direct 模式现有行为零变化。
- 人的队长：成员 run 结束的回执、评论、失败一律通知负责人；direct 模式成员间移交（智能体成员之间）保持现状；移交失败回收目标为负责人 → 通知而非 run。
- 队详情页接力区在人的队长下显示「人工派活」说明文案。

**F4 评论唤醒**
- 智能体队长的队：评论唤醒队长 run（现有）。
- 人的队长的队：评论通知负责人（`new_comment` 组，可静音），@ 负责人走 `mentioned` 不可静音。

**F5 失败回收**
- 智能体队长：现有回收路径。
- 人的队长：`task_failed` 类通知投递负责人收件箱，附「重新派活」入口；不自动重试。

**F6 队长离场**
- 移除工作区成员 / 成员主动离开：若其负责 N 个小队，阻断并返回小队清单（错误码 `member_leads_squads`），换帅后放行，逐队校验。
- 自助换帅的前提：D15 让现任人队长可管理自己负责的小队（含换帅），不依赖创建者在线；阻断提示同时给出「自行换帅」与「联系创建者 / 管理员」两条路径。
- 私有智能体队长的访问语义不变（memberCanWireAgent 只作用于智能体队长分支）。

**F7 归档小队**
- 现有确认文案已说明「当前负责的任务转交给队长」；人的队长下转交目标为负责人本人（直接 member 指派），确认弹窗文案显示具体接收人；主任务的子任务随主任务归属不变，未指派子任务由新 owner 继续派活。
- 指向该队的 autopilot：智能体队长 → 现有 `TransferSquadAutopilotsToLeader` 改写；人的队长 → 无法改写为 agent，改为逐条 `paused`（`squad_leader_not_runnable`）+ 通知创建者。


**F8 人工任务拆解（拆解面板）**

- 入口：收件箱「去派活」、issue 详情页「拆解」按钮（人的队长的队上的 squad 指派 issue 显示）；队详情「规划」tab 待派活队列（P1.5 上线后生效，见 F9）。
- 面板形态：主任务上下文（标题 / 描述 / 验收标准）+ 子任务草稿行列表：
  - 逐行快速添加：标题 + 负责人（成员 / 智能体分组，默认限定本队成员）+ 阶段 + 截止日（可选）；
  - **多行粘贴批量起草**：粘贴多行文本（支持 Markdown 任务清单 `- [ ]`）一键生成草稿行，再逐行修 assignee；
  - **智能体起草建议**（可选辅助）：复用现有 comment → sub-issue 的智能体起草模式（`createCommentSubIssue` agent 流），智能体产出拆解建议，人逐条确认 / 修改后落库——AI 起草、人拍板，符合混编语义；
  - 保存 = 批量创建子任务（`parent_issue_id` 指向主任务）+ 逐行指派。
- 触发语义：子任务指派给智能体成员 → 创建即走直接 agent 指派路径（立即产生 run）；指派给人成员 → 走现有 member 指派通知；未指派的子任务留在树上待派（默认允许）；「待派活」在全部子任务已指派、或主任务被改派脱离队之前不解除（与 4.7 P6 判定一致）。
- 主子任务维护：树上支持改名 / 换负责人 / 改阶段 / 调序（`position` 已有）删除（应用层清理，现有 sub-issue 能力）；层级深度沿用现有父任务环检测（上限 10 层，`handler/issue.go`）。

**F9 任务规划视图（小队规划页）**

- 位置：队详情新增「规划」tab（智能体队长的队同样可用，仅信息视图；「拆解 / 派活」操作仅人的队长的队开放）。
- 三个区域：
  1. **待派活队列**：squad 指派、尚未完成派活的 issue（含未落实子任务的），一键进入 F8；
  2. **主子任务树**：每棵树 = 队上的主 issue + 子任务，节点显示负责人（多态头像）、状态、阶段、截止日、阻塞徽标；按负责人 / 阶段 / 状态分组切换；支持行内编辑与拖拽调序；
  3. **负载概览**：按成员聚合「进行中 / 待办」计数（人的负载 + 智能体 active issues，数据源同成员状态端点），overload 高亮。
- 依赖标注：blocker 关系以徽标 + tooltip 呈现（「被 MUL-130 阻塞」），不做画布连线；视图内提供「按依赖拓扑排序」开关（P2）。
- 过滤与批量：树上多选子任务 → 批量改派 / 改阶段 / 改截止；与现有 issues surface 的批量工具复用同一 action 层（`IssueSurfaceActionsProvider` 模式）。

### 3.3 权限模型

| 动作 | 规则 |
| --- | --- |
| 设人为队长 | `canManageSquad`（owner/admin 或创建者，现有 MUL-4223 语义）∧ 目标是活跃非 guest 工作区成员 |
| 设智能体队长 | 现有：canManageSquad ∧ memberCanWireAgent |
| 人的队长派活给成员智能体 | 队长必须能调用该智能体（memberCanWireAgent，同人手动指派一致）；不可用时 UI 置灰给原因，API 返回 403 |
| 人的队长指派成员 / 自己接 | 与普通成员指派权限一致 |
| 拆解 / 维护子任务 | 沿用现有 issue 编辑权限（不新增队长专属权限）；拆解面板的负责人候选默认限定本队成员，但不做硬限制 |
| 规划视图可见 | 队详情现有可见范围（工作区成员可见队详情，遵循现有访问控制） |
| 人的队长接收通知 | 派活请求（`squad_dispatch_requested`）始终投递不可静音（registry 空组先例）；评论 / 状态等跟进通知沿用可静音的既有分组 |
| 人队长管理自己的小队 | 现任人队长获得 `canManageSquad`（成员 / 角色 / 描述 / 换帅）；创建者与管理员权利不变（D15） |

### 3.4 Autopilot 规则

| 场景 | 行为 |
| --- | --- |
| 创建 / 更新：目标队队长是人 | 拒绝：`squad leader is a human member; pick an agent-led squad`（错误码 `squad_leader_not_runnable`），UI 在选择器中预过滤并给原因 |
| 队长智能体 → 人（运行期） | 事务内暂停该队全部活跃 autopilot + 通知创建者（对齐 runtime 解绑先例） |
| 队长人 → 智能体（运行期） | 不自动恢复；创建者在 autopilot 页看到暂停原因与新负责人，显式恢复（与 runtime 重绑后的显式恢复一致，避免「换帅即全量开闸」） |
| 队长智能体解绑运行时 | 现有暂停逻辑不变，SQL 增补 `leader_type='agent'` 守卫防止人的队长被误关联 |

### 3.5 UI 设计

| 页面 | 改动 |
| --- | --- |
| 建队 / 队设置 | 负责人选择器多态（成员 / 智能体分组）；智能体行保留运行时状态提示，人行显示工作区角色 |
| 小队列表 | 负责人列多态头像（`ActorAvatar`；成员预览 avatar stack 已多态，可参考 `squads-page.tsx`） |
| 队详情 · 成员区 | 负责人 chip 支持人；人的队长行不推导运行状态，仅显示角色；「设为队长」对人成员开放 |
| 队详情 · 状态区 | 人的队长的队新增「待派活」聚合提示（队上有挂起 issue 的计数） |
| 队详情 · 接力区 | 人的队长下显示「人工派活」说明；智能体队长下文案不变 |
| Autopilot 表单 | 队选择器过滤人的队长的队，行上给原因徽标 |
| 收件箱 | 复用现有 issue 通知样式；负责人通知带「去派活」动作直达拆解面板 / 规划视图 |
| 拆解面板 | 主任务上下文 + 草稿行列表 + 多行粘贴 + 智能体起草入口（复用 comment sub-issue agent 流 UI 模式）；保存前可整体放弃 |
| 队详情「规划」tab | 待派活队列 + 主子任务树 + 负载概览；树节点行内编辑、拖拽调序、依赖徽标；智能体队长的队为只读信息视图 |

移动端（`apps/mobile`，独立客户端）：squad 查询 / 详情同步 `leader_type`，负责人头像多态；P1 提供通知、只读规划、单条新增子任务与「指派给成员」派活；拆解面板完整体验（批量粘贴 / 智能体起草 / 拖拽）在 web/desktop（实施前按 `apps/mobile/AGENTS.md` 验证要求执行）。

### 3.6 文案与国际化

- 新增文案键：负责人选择器分组、`待派活`、`人工派活`、拆解面板与规划视图、autopilot 拒绝 / 暂停原因、换帅确认提示、`member_leads_squads` 错误引导。
- 同步更新 `packages/views/locales/*` 与 `apps/mobile/locales/*` 的 squads 相关 JSON（en / zh-Hans / zh-Hant / ja / ko / ru / fr / es）。
- 用户文档：`apps/docs/content/docs/squads*.mdx` 全部 8 个 locale 更新「负责人可以是人或智能体」及派活流程；autopilot 文档同步互斥规则。

---

## 4. 技术方案

### 4.1 数据模型

```sql
-- 实施时取当前最高编号 + 1（撰写时最高 763；姊妹方案拟占 764，提交前 rebase 确认）
ALTER TABLE squad ADD COLUMN leader_type TEXT NOT NULL DEFAULT 'agent';
ALTER TABLE squad ADD CONSTRAINT squad_leader_type_check
    CHECK (leader_type IN ('agent', 'member'));
-- 仓库规则：不加外键。删除既有 agent 外键，关系校验移入应用代码。
ALTER TABLE squad DROP CONSTRAINT squad_leader_id_fkey;
```

要点：
- `DEFAULT 'agent'`：存量零迁移、语义不变；PG 11+ 带默认加列为元数据操作。
- 不加任何新索引（现有 `idx_squad_workspace` 覆盖列表路径；leader 关联均从 squad 行出发，无反向查找热点）；若实施中出现新的并发索引需求，遵守 CONCURRENTLY + `server/cmd/migrate/main.go` 注册规则，且单独成文件。
- 应用层不变式（写入事务内校验）：
  - 人的队长：活跃非 guest 工作区成员（事务内 `LockActiveMember`，复用 `addHumanSquadMember` 的锁模式）；自动插入成员行；
  - 智能体队长：工作区内未归档 agent + memberCanWireAgent（现有）；
  - 队长必须同时在成员表（auto-add 语义不变）。

### 4.2 负责人解析抽象

新增服务层 `ResolveSquadLeader(ctx, squad) → LeaderResolution`：

```go
type LeaderResolution struct {
    Kind   string // "agent" | "human" | "unavailable"
    Agent  db.Agent        // Kind==agent
    UserID pgtype.UUID     // Kind==human
    Reason string          // unavailable：agent 缺失 / 已归档 / 人已离场
}
```

约束：
- 所有 squad → leader 链路（触发、接力、回收、autopilot、wakeup、involved）必须经此解析；`rg "squad.LeaderID"` 清点后仅允许解析器与写路径（换帅）直接触达。
- `unavailable` 一律 fail-closed：智能体队长维持现有 decline reason；人的队长的「不可用」仅发生在人已离场（由 F6 阻断，理论上不可达，防御性返回不产生 run）。

### 4.3 调度链路改造点清单

| # | 链路 | 现状 | 新规则 | 落点 |
| --- | --- | --- | --- | --- |
| D1 | issue 指派 / 状态触发 | squad 分支 `GetAgent(squad.LeaderID)` → run | 经解析分支：agent → 现有；human → 通知负责人，无 run，标记待派活 | `service/issue_trigger.go` |
| D2 | 评论触发 | 唤醒队长 run | human → `new_comment` 通知；@ 负责人 → `mentioned` | `handler/comment.go` |
| D3 | 接力 leader 模式 | 成员回执唤醒队长 run | human → 通知，无 run | `service/squad_handoff.go` |
| D4 | direct 失败回收 `squadDirectHandoffLeader` | 回收至队长 agent run | human → `task_failed` 投递负责人，无 run | `service/squad_handoff.go` |
| D5 | workflow 步骤回填 `leader_id` | step handler 改写为 leader agent | human → 自动步骤降级为「通知负责人确认」的人工步骤；不拒绝含自动步骤模板的队（Q3 倾向） | `queries/issue_workflow.sql`、`service/workflow_squad_handoff.go` |
| D6 | Autopilot 准入 `validateAutopilotAssignee` | 锁队 + 锁队长 agent 校验 | leader_type 分支：human → 422 `squad_leader_not_runnable`（不锁 agent） | `handler/autopilot.go` |
| D7 | Autopilot 解析 / 暂停 | `s.leader_id = ANY(agent_ids)` join | 全部加 `s.leader_type='agent'` 守卫；新增 `PauseAutopilotsByHumanLeader`（换帅事务内调用） | `queries/autopilot.sql`、`handler/squad.go` |
| D8 | 归档转移 `TransferSquadAssignees` / `TransferSquadAutopilotsToLeader` | 改写为 leader agent | human：issue → 负责人 member 指派；autopilot → 逐条 paused + 通知创建者 | `queries/squad.sql`、`handler/squad.go` 归档事务 |
| D9 | 涉及范围 `ListInvolvedSquads` / issue involved predicate | `JOIN agent ON leader_id ∧ owner` | 必要扩展仅两分支：`（leader agent 属于我）OR（leader 是我）`；「我是成员」会扩大全体小队的涉及语义，与本特性无关，移入 Q8 单独决策 | `queries/squad.sql`、`queries/issue.sql` |
| D10 | workspace wakeup join | `LEFT JOIN agent leader ON id=sq.leader_id` | 加 `leader_type='agent'` 条件；human 分支仅参与计数，不产生 agent 唤醒 | `queries/workspace_wakeup.sql` |
| D11 | 评估记录 `only the squad leader agent can record evaluations` | 队长 agent 专用 | human → 端点对人队长开放等价动作（UI 按钮），鉴权 `canManageSquad ∨ 是队长本人` | `handler/squad.go` |
| D12 | 简报 briefing | 队长 run 注入 prompt | human → 结构化摘要随派活通知发出，无 run 注入 | `handler/squad_briefing.go`、`internal/daemon/prompt.go` |
| D13 | 成员移除 / 离场 | 无队长关联校验 | 移除前 `SELECT … WHERE leader_type='member' AND leader_id=user` 存在即阻断（`member_leads_squads` + 小队清单），在成员移除事务同一加锁域内校验 | 成员移除 handler（workspace / 订阅清理链） |
| D14 | 归因 attribution / 指标 | 按队长 agent 归因 | human 队长动作归因到人；指标 label 增加 leader_type 维度 | `internal/attribution`、`internal/metrics` |
| D15 | 管理权扩展 `canManageSquad` | owner/admin 或创建者 | 增加现任**人**队长：可维护成员 / 角色 / 描述并自行换帅（智能体队长不适用，其管理面不变）；是 F6 离场自助换帅的前提 | `handler/squad.go` |

### 4.4 API 设计与兼容

- 响应：`Squad` 增加 `leader_type`（`agent` 缺省语义由服务端始终显式返回，不依赖客户端默认）；`leader_id` 语义扩展为「负责人实体 UUID（任一类型）」。老客户端经 zod + `parseWithFallback` 忽略新字段，不受影响；web/desktop schema 与 mobile 独立 helper 双侧同步。
- 请求：`UpdateSquad` 增加 `leader_type`；缺省按现行为处理为 `agent`（保证旧客户端不可隐式把队变为人队长）。`leader_type=member` 时忽略 `memberCanWireAgent`，改走活跃成员校验。
- 错误码新增：`squad_leader_not_runnable`（autopilot 准入）、`member_leads_squads`（成员移除阻断），响应体附小队清单 / 原因，前端引导。
- 每个 touched endpoint 补 malformed-response 测试（API Compatibility 规则）。

### 4.5 服务端内部通知

- 复用 inbox 投递（`internal/inbox`）：人的队长通知走既有 `new_comment` / `mentioned` / `task_failed`（各自既有可静音分组）+ 新增类型 `squad_dispatch_requested`（注册进 `registry.go` 与前端 `InboxItemType` 对齐）。该类型**始终投递**（registry 空组，语义同 `app_action_requested`），不新增可静音分组。
- 去重：以 (squad, issue) 为幂等键，重复触发刷新同一条通知（附带最新动态）；issue 派活解除（见 P6）后未读通知自动标记完成（现有 mark-read 机制）。

### 4.6 并发与锁

- 换帅事务锁序：`LockSquadForUpdate` → （agent 分支）`LockAgentForAutopilotAssignment` ／（human 分支）`LockActiveMember`。两个分支互斥，human 分支不触碰 agent 锁，不引入 MUL-9501 的反向锁序；enqueue 锁序（agent → workspace/issue/runtime FOR KEY SHARE）不受影响。
- Autopilot 准入 human 分支：仅 `LockSquadForAutopilotAssignment`（FOR SHARE），随后返回 422，不锁 agent —— 与既有注释「caller subsequently locks the same leader Agent」的约定兼容（human 分支不发生后续 agent 锁）。
- D7 的暂停与换帅同事务提交，autopilot 调度 tick 与换帅竞态由 FOR UPDATE squad 行锁串行化（调度侧已按队锁）。

### 4.7 人工拆解与规划视图（技术落点）

现有基础（零新增表）：
- 主子任务：`issue.parent_issue_id` + `position` 排序 + 环检测（父链上溯 ≤10 层）+ 子任务完成联动（`children_done` 通知 / 父状态契约测试已存在）；
- 创建：创建接口支持 `parent_issue_id`（workspace 归属在查询层强制）；
- 智能体起草：comment → sub-issue 的 manual / agent 双流已在 `createCommentSubIssue` 落地。

新增 / 改造：

| # | 项 | 方案 |
| --- | --- | --- |
| P1 | 拆解面板 | 纯前端组合：现有创建 mutation（`parent_issue_id`）批量调用 + 乐观草稿行本地状态（Zustand 客户端态，不持久化）；失败行回滚并保留草稿 |
| P2 | 批量粘贴解析 | 前端纯函数（解析 Markdown 清单行），DOM-free `.test.ts` 覆盖解析矩阵 |
| P3 | 智能体起草接入 | 复用 `createCommentSubIssue` agent 流；建议卡片上的「采纳 / 修改 / 放弃」逐条确认 |
| P4 | 规划聚合端点 | `GET /api/squads/{id}/planning`：一次返回队上 squad 指派 issue + 各自子树（深度 ≤2，含 assignee / status / stage / blocker 徽标 / position），避免前端 N+1；workspace 过滤在 SQL 层；数据与成员状态端点共享来源 |
| P5 | 树行内编辑 | 复用现有 issue patch mutation（assignee / stage / position / due）；拖拽调序走现有 `position` 重排逻辑 |
| P6 | 待派活判定 | issue 仍为 squad 指派 ∧（无子任务 ∨ 存在未指派子任务）→ 计入待派活；解除 = 主任务被改派脱离队（指派成员 / 智能体 / 负责人自己）∨ 全部子任务均已指派；解除时去重通知随之完结 |
| P7 | 移动端 | P1 先做只读规划视图 + 单条拆解（新增子任务）；拖拽与批量后置 |

**不新增数据库表**；规划视图首版允许前端组合现有查询降级（聚合端点未上线时 N+1 但受队规模约束），端点作为性能项交付。

### 4.8 开放问题（评审时定）

| # | 问题 | 倾向 |
| --- | --- | --- |
| Q1 | 人的队长长期缺位（离职未换帅被 F6 阻断，但通知无人读）是否需要升级机制（如 N 天未处理通知工作区 owner） | P2 再议，先靠阻断保护 |
| Q2 | 通知聚合：队负责人高频触发时是否 digest | 先逐条 + 可静音，观察量级 |
| Q3 | workflow 自动步骤模板 + 人的队长：建队时拒绝还是降级为人工步骤 | 降级为人工步骤（通知负责人确认），模板不拒绝 |
| Q4 | P3 dispatcher：人的队长 + 指定派活智能体（`dispatch_agent_id`），autopilot 允许 | 独立方案评审 |
| Q5 | 组织树深度 / 循环检测策略 | parent 唯一 + 应用层 BFS 深度上限（如 5） |
| Q6 | 拆解面板默认负责人：逐行手选 vs 默认「待分配」 | 默认「待分配」，避免误触发 agent run |
| Q7 | 智能体起草拆解是否消耗 app 调用配额 | 是，与现有 agent 流一致，入口文案标注 |
| Q8 | 「我是成员」是否纳入「涉及我的」判定 | 独立决策：会改变全体小队的涉及语义，与本特性解耦（D9 暂不纳入） |

---

## 5. 风险分析

| # | 风险 | 场景 | 影响 | 缓解 |
| --- | --- | --- | --- | --- |
| R1 | **人的队长误入 agent run 路径** | 清点遗漏：某条链路直查 `leader_id` 当 agent 用（如未列入 D1–D14 的小路径） | 对人 UUID 调 `GetAgent` 失败 → 触发被 decline（行为退化不崩溃），或更糟：UUID 恰好命中其他 agent → 错误派活 | `ResolveSquadLeader` 收口 + `rg "squad.LeaderID|squad\.leader_id"` 清单评审作为 PR 门禁；fail-closed decline；补「人的队长全链路无 run」不变式测试 |
| R2 | **通知可靠性：任务停滞** | 通知投递失败 / 用户静音全部分组 | 人的队长的队任务无人认领，且无重试机制（不像 agent run 有调度重试） | 待派活状态在队详情页可见（不只靠通知）；`squad_dispatch_requested` 始终投递不可静音（空组）；与现有 inbox 投递同事务写入，失败则触发事务回滚（通知与状态变更原子） |
| R3 | **FK 移除后悬空负责人** | 智能体被硬删（未来路径）、人被移出工作区未走 F6 校验 | 队无法解析负责人，任务永久 decline | F6 移除阻断；应用层清扫检查清单（agent 删除、成员移除、工作区解散三个事务均需处理 squad leader）；`unavailable` fail-closed + 队详情页显示「负责人不可用」而非静默失败 |
| R4 | **归档转移破坏**（TransferSquadAssignees / TransferSquadAutopilotsToLeader 隐含 agent 假设） | 归档人的队长的队：autopilot 被改写为人 UUID 的 agent 指派 → 准入失败静默跳过 | autopilot 全部失效且难排查 | D8 分支：human → issue 转负责人 member、autopilot 逐条 paused + 通知；归档事务测试覆盖两类队长 |
| R5 | **Autopilot 静默停摆** | 换帅触发暂停，创建者不知情 | 自动化中断，业务感知滞后 | 暂停与通知同事务；autopilot 页暂停原因文案更新（新 pause_reason 的展示）；恢复需显式操作并有引导 |
| R6 | **锁序回归（MUL-9501 同类）** | 换帅 human 分支误锁 agent 行，或与 enqueue 锁序交叉 | 死锁 | 4.6 节锁序约定写入代码注释；`squad_handoff` / 换帅事务的并发测试；human 分支绝不触碰 agent 锁作为评审红线 |
| R7 | **涉及范围语义漂移** | D9 三分支 OR 改动影响「我的工作」/ dashboard / 性能列表 | 用户看到范围变化（多出自己负责 / 参与的队）或谓词性能退化 | agent 子集语义用既有测试锁定不变；新增分支仅做 OR 扩展；谓词改写后跑 perf 套件（`e2e/perf` 相关用例） |
| R8 | **权限混淆：人队长派活越权** | 人的队长把活派给自己无权调用的私有智能体 | 绕过 memberCanWireAgent 语义 | 3.3 规则：派活给智能体须 memberCanWireAgent，API 403 + UI 置灰；测试覆盖私有智能体用例 |
| R9 | **API 兼容回归** | 老客户端 / mobile 未同步：leader_id 当 agent 渲染（头像 404）、UpdateSquad 未传 leader_type 语义歧义 | 老版本 UI 异常、误换帅 | 服务端永远显式返回 leader_type；缺省 leader_type=agent 保持旧行为；web/desktop zod fallback 测试 + mobile helper 同步改造列入 P1 验收 |
| R10 | **产品概念混淆** | 团队 vs 项目组边界不清；用户期待人的队长自动派活 | 支持成本、信任损耗 | 文档与空态文案明确分工（2 节职责表）；「人工派活」文案显式表达；dispatcher 列为 P3 独立决策（Q4） |
| R11 | **性能** | D9 谓词扩展、D10 wakeup join 分支、通知写入增加 | 列表 / 唤醒链路延迟上升 | 谓词保持 sargable（OR 分支各自可走索引）；wakeup 仅加常量条件；通知写入与状态变更同事务（无额外往返）；上线前对 involved / wakeup 查询 EXPLAIN 基线对比 |
| R12 | **迁移风险** | 约束名漂移（`squad_leader_id_fkey` 非默认命名）、CHECK 校验锁表 | 迁移失败 / 阻塞 | 迁移脚本先查 `pg_constraint` 确认实际名（084 未显式命名，默认名为 `squad_leader_id_fkey`，实施时验证）；squad 表行数量级小，CHECK 全量校验可接受；按仓库规则 rebase main、编号取最高 + 1、`go test ./cmd/migrate ./internal/migrations` |
| R13 | **评估 / 简报等队长专用端点**（D11/D12）遗漏适配 | 人的队长触发 403 / 空行为 | 功能缺口，体验断裂 | D 清单逐项验收；`rg "leader agent"` 清点 handler 内队长鉴权点 |
| R14 | **拆解面板误触发 run** | 批量保存时子任务默认指派了智能体，人还没确认就触发 run | 意外消耗运行 / 配额，撤销成本高 | 默认「待分配」（Q6）；批量保存一次性提交，保存前的草稿不产生任何写操作；保存确认弹窗列出将触发的智能体数量 |
| R15 | **规划视图性能**（大树 / 大队） | 队上几十个主任务 × 每棵十几个子任务，前端 N+1 / 拖拽频繁 patch | 页面卡顿、请求风暴 | P4 聚合端点（深度 ≤2 + 分页）；树虚拟滚动（复用 issue surface 虚拟化模式）；拖拽调序合并为单次 position patch |
| R16 | **范围蔓延：规划视图变成项目管理工具** | 里程碑 / 甘特 / 资源排期需求涌入 | 偏离小队定位、与项目视图重复 | 非目标明确：树 + 依赖标注为界；项目级排期走项目视图；评审时按本节边界卡需求 |

---

## 6. 测试计划

| 层 | 覆盖 |
| --- | --- |
| 迁移 | `go test ./cmd/migrate ./internal/migrations`；存量队 leader_type='agent' 断言；约束名验证 |
| 服务层（不变式） | 人的队长的队全触发源（assign / status / comment / handoff / failure / wakeup）**零 agent run** 断言矩阵；智能体队长路径回归（现有测试全绿） |
| 服务层（分支） | ResolveSquadLeader 四态（agent / human / unavailable-agent / human 离场防御）；换帅 agent↔human 的 autopilot 暂停与守卫 |
| Handler | autopilot 准入 422、归档转移两类队长、成员移除阻断 `member_leads_squads`、评估端点人队长开放、API schema malformed 测试 |
| 权限 | 人队长派活私有智能体 403；guest 设队长拒绝；canManageSquad 边界（现任人队长自管 / 换帅；创建者与管理员权利不变） |
| 并发 | 换帅 × autopilot tick 交错；human 分支锁序（无 agent 锁）断言 |
| 前端 | 队详情人队长渲染、待派活计数、autopilot 选择器过滤（views 组件测试，mock Zustand callable 形态与 `@multica/core/api`） |
| 前端（拆解 / 规划） | 粘贴解析矩阵（node 环境 `.test.ts`）；拆解面板批量保存（部分失败回滚保留草稿）；默认待分配不触发 run；规划树行内编辑与拖拽调序；负载概览聚合 |
| E2E（拆解闭环） | 通知 → 拆解面板 → 批量创建 + 指派 → 子任务 run / 通知 → 全部完成 → 主任务待派活解除 |
| E2E | 建队（人的队长）→ 指派 → 通知 → 派活 → 完成闭环（TestApiClient 夹具） |
| 文档 | squads / autopilot 文档 8 locale 链接与引用检查；`git diff --check` |

## 7. 分期计划

| 阶段 | 范围 | 出口标准 |
| --- | --- | --- |
| P1 负责人多态 + 拆解 | 迁移 + ResolveSquadLeader + D1–D14（除组织树）+ API + web/desktop/mobile UI + 通知类型 + 拆解面板（F8）+ 全 locale 文档 | 测试计划全绿；智能体队长零回归；灰度一个工作区验证人的队长闭环（含拆解派活）一周 |
| P1.5 规划视图 | 小队「规划」tab（F9：待派活队列 / 主子任务树 / 负载概览）+ P4 聚合端点 + 拖拽调序 + 依赖徽标 | 规划视图上线；大队伍（50+ 主任务）滚动与批量操作流畅度达标 |
| P2 组织语义 | `parent_squad_id` 组织树（应用层校验 / 环检测 / 树视图）；D9 谓词随树状「我的组织」视图复核 | 组织树 CRUD + 视图上线；深层级性能达标 |
| P3 dispatcher（独立评审） | 人的队长 + `dispatch_agent_id`：autopilot 触发 → dispatcher 智能体拟派 → 人确认（或全自动阈值） | Q4 决策后另立方案 |

## 8. 发布与文档清单

- [ ] 迁移编号 rebase 确认（姊妹方案 764 拟占用）
- [ ] `apps/docs/content/docs/squads*.mdx` × 8 locale：负责人多态、派活流程
- [ ] `apps/docs/content/docs/autopilot*.mdx`（如存在对应页）：人的队长互斥规则
- [ ] inbox 文档：新通知类型（始终投递语义）
- [ ] issues 文档（sub-issues 相关页）：拆解面板与规划视图入口；locale 兄弟页同步
- [ ] UI 变更附 GIF / 截图（换帅、派活、autopilot 暂停）

---

## 9. 相关工作与扩展点

`docs/product-design/agent-template-personal-companion.md`（企业级智能体模板 + 个人 AI 伙伴）与本方案正交，已对齐的衔接点：

- **Dispatch 工具边界校验（Phase 2）**：插入层在「负责人解析 → 创建 run」之间。本方案的 `ResolveSquadLeader` 收口（4.2）与 enqueue 分离（4.6）天然提供了这个中间层，落点见 `service/issue_trigger.go` 的扩展点注释与 `EnqueueTaskForSquadLeader` 文档；校验不进入解析逻辑，人的队长的路径不经过它。
- **成员移除并行阻断（Phase 3）**：`member_leads_squads` 已抽取为可注册的 pre-removal check（`workspace.go`：`MemberRemovalCheck` + `registerMemberRemovalCheck`，种子检查在 `New()` 注册）。`member_supervises_agents` 注册后与既有阻断并列运行，多阻断合并为一条 `member_removal_blocked` 响应（结构化 `blocks` 数组，逐块带 code / items）。
- **项目智能体成员制叠加（Phase 2）**：`projectaccess` 准入判定与模板边界校验串联，与本方案的调度链无耦合。
- **规划视图能力边界（Phase 3 后）**：F9 负载概览可消费 `GET /api/agents` 的 `inheritance` 摘要（红线 / 工具范围），纯前端增强。

`effectiveAgentMember` 的计算时判定（JOIN，不做缓存）与本方案一致，双方实时计算语义保持统一。

### 9.1 D3/D4 的最终形态：委派订阅而非专用回执管道

接力回执（D3）与失败升级（D4）落地时复用了平台的委派订阅机制（migration 249 的 `reason='delegated'` + delegated 投递层），没有新建小队专用回执管道：人队长把小队工作派给直接负责人时（assignee 离开小队），负责人自动以 delegated 层订阅该 issue（`subscriber_listeners.go` 的 `subscribeSquadLeaderAsDelegatedWatcher`，带 `LockSubscriberWrites` 防幽灵订阅）。完工的状态移交（done / in_review）、失败（`task_failed` 恒达）、提及即由此送达负责人，静音规则与所有委派工作一致。派活请求的完结标记（notification listeners）与订阅写入是同一事件的两面。
