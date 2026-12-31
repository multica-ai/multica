# 需求规格：multica 一体化 DEMO 插件 demo-showcase

版本：v1.1（主人已审核通过，2026-12-31） · 追踪条目：#39（项目协调）
决策过程：grill-me 两轮共 13 项决策，全部由主人逐题确认（第一轮 6 项 + 第二轮 7 项），无静默假设。
变更记录：v1.0→v1.1 新增 §5.1 业务场景（「验收助手」人设 + a–h 逐点场景，与实现已对齐）；主人审核通过，含「规格随 PR 入库留痕」约定。

## 1. 背景与目标

multica 已建立插件机制（plugins_v1，当前 feature flag 默认关闭）。需要创建一个 DEMO 插件，能**体现插件机制的各个关键点**，并**充分验证插件机制的能力**。

**双重定位**：既是后续插件开发者的官方样例，又是插件机制的系统性验证工具。

## 2. 非目标

- 不携带任何真实业务功能——纯机制演示
- 不追求产品级视觉设计，但 UI 必须与 multica 风格一致（见 §5.9）
- 不改动产品默认配置（feature flag 默认值保持关闭）
- 不做多插件 marketplace/registry 相关内容（机制本身尚无此能力）

## 3. 交付物

| 交付物 | 位置 | 说明 |
|---|---|---|
| DEMO 插件 | `examples/plugins/demo-showcase/` | key：`ai.multica.demo-showcase` |
| 最小 hook 服务 | 随 DEMO 附带，Node 单文件 | 与 deploy-sentinel 同模式 |
| README 教程 | 随 DEMO | self-contained：环境清单、双通道发布、演示点→机制能力对照表、端到端指南 |
| 自动化测试 | 跟随现有示例测试模式 | 见 §6 |
| 交付形式 | PR（分支 `liaoweimin74/demo-showcase-plugin`） | |

## 4. 技术形态约束

跟随插件机制原生主路径，不另起炉灶：
- manifest：`multica.plugin.json` v1 严格 schema（未知字段拒绝）
- surface：@multica/plugin-sdk，产物为**单文件经典脚本**（需极简 bundle 脚本）
- hook transport：http，走本地开发豁免通道
- 不使用 `sidebar_panel`（宿主未启用该 capability）

## 5. 机制关键点覆盖清单（全部纳入）

| # | 关键点 | 验证内容 |
|---|---|---|
| a | surface 闭环 | issue_panel + page 双 surface；SDK 桥接；Action API（context/issue/comment/storage）真实调用；via_plugin_id 落库 |
| b | config + secret | 宿主表单渲染 string+secret；secret 不回读、不进 iframe、不进 hook body |
| c | manual/ui hook + 回调 | HMAC 验签（X-Multica-Signature）；callback token 5 分钟 TTL 与用毕吊销；invocation 记录与设置页排查视图 |
| d | 事件订阅 | comment.created 异步投递不阻塞宿主；重试/熔断行为可观察 |
| e | storage 双 scope | user + workspace 读写；配额行为；卸载清理 |
| f | 生命周期断言 | 禁用→iframe/Action/token 全 403；升级→config prune；卸载→skill/storage/secret/invocation 全清 |
| g | 加分项（二选一定此项） | page surface + 实体表（体现 UI 一致性要求） |
| h | 发布双通道 | 设置页 zip 上传 + `MULTICA_PLUGIN_DIR` 本地目录开发发布（+dev.N） |

### 5.9 UI 一致性

DEMO 的 surface 使用宿主推送的主题 token（SDK 已支持），视觉风格对齐现有示例（hello-panel/qa-suite），不引入自有设计体系；切换主题时视觉跟随。

### 5.1 业务场景（「验收助手」人设）

插件人设：围绕 multica issue 的验收流程演示全部机制关键点。连贯走查路径：装插件 → 配模板 → 面板看卡片 → 点生成摘要 → 发评论看计数 → 改配置升级 → 禁用看失效 → 卸载看清理。

| 关键点 | 业务场景 | 演示/观察点 |
|---|---|---|
| a | issue 详情「验收卡片」面板（验收状态/评论数/个人备注）+「验收控制台」整页 | 面板与页面渲染、桥接握手、Action API 三重权限、via_plugin_id 落库 |
| b | 配置「摘要模板文案」（string）+「通知密钥」（secret） | 宿主表单渲染、secret 不回读、hook 请求只带模板 |
| c | 点「生成验收摘要」→ 服务验签后回调写一条按模板生成的验收评论 | 验签通过/篡改拒绝、callback token 5 分钟 TTL、invocation 可排查 |
| d | 每条新评论触发「讨论计数」，服务可开关失败观察重试/熔断 | 异步投递不卡宿主、重试退避、熔断 |
| e | user=个人备注偏好；workspace=全队讨论统计 | 两 scope 隔离、配额、卸载清理 |
| f | 运维演练：禁用→全 403、升级→配置修剪、卸载→全量清理 | 每步状态一致性 |
| g | 「验收控制台」上对检查项实体做完整增删改查 | 实体字段契约、宿主保留列、UI 主题跟随 |
| h | 首次 zip 上传正式发布 → 迭代用本地目录发布（+dev.N） | 两通道可用、版本不可变（重复版本 409） |

README 必须包含「场景 → 组件/文件/机制能力」对照表。

## 6. 验收标准

1. **可手动运行**：按 README 在本地全流程走通——环境启用 → 发布（双通道各一次）→ 管理员两步同意安装 → 逐项验证 §5 a–g → 升级（prune）→ 禁用（403 断言）→ 卸载（全量清理断言）
2. **自动化测试全绿**：
   - `plugincontract` examples_test 契约可安装性
   - 服务端 DB 测试以真实 manifest 驱动安装/升级/卸载断言（参考 plugin_example_test.go 装 deploy-sentinel 的做法）
   - 不做 Playwright E2E（后续迭代）
3. **README self-contained**：每个演示点标注验证了机制哪条能力；含环境启用清单：`plugins_v1` / `MULTICA_PLUGIN_SECRET_KEY` / `MULTICA_PLUGIN_SURFACE_ORIGIN` / `MULTICA_PLUGIN_DIR` / `MULTICA_PLUGIN_API_URL`——只写清单，不改产品默认值
4. **hook 服务本地可跑**：仓库内附 Node 单文件服务，走 `MULTICA_PLUGIN_DEV_ORIGINS` 豁免通道，验签/回调/重试观察全流程本地可验证

## 7. 已知机制坑（实现约束）

1. callback token 进程内存态（多实例/重启提前失效）→ 测试按单实例假设
2. surface entry 单文件经典脚本、无模块语法 → 需极简 build/bundle
3. `sidebar_panel` 宿主未启用 → manifest 不用
4. 存储配额并发超卖是已接受项 → 测试断言不按精确字节
5. hook 公网 HTTPS 强制 → 本地开发必须 dev 豁免通道（豁免不放宽 net: 白名单）
6. agents/entities 扩展未纳入 capability gate（行为不对称）→ DEMO 不依赖，知晓即可

## 8. 流程约定

1. 实现完成 → worker 开 PR 即停
2. **PR 先发群里由主人审核**（主人 2026-12-31 指示）；主人通过后才流转
3. 代码复核（独立审查，产出带行号问题清单）
4. 系统测试（10 条用例已先行建立，条目 #41）

## 9. 事实底座

只读调查报告：commit 110042111，全部结论附文件+行号证据。机制全貌：manifest 严格契约 → 发布不可变 zip 版本 → 管理员两步同意安装 → 快照驱动运行时；能力面 = 沙箱 iframe surface + 5 类 hook 触发器 + Action API + KV 存储 + 实体表 + agent/skill 贡献；隔离 = net: scope、CSP、mpi_/mpc_ 双 token、三层权限检查。

## 10. 决策留痕（grill-me 完整记录）

| 轮次 | 题 | 决策 |
|---|---|---|
| 1 | 1 定位 | 官方示例+验证工具双重定位 |
| 1 | 2 存放 | multica 仓库内 |
| 1 | 3 验收 | 手动 DEMO + 自动化测试两者都要 |
| 1 | 4 技术形态 | 跟随机制原生主路径 |
| 1 | 5 交付 | PR + README/教程 |
| 1 | 6 边界 | 纯机制演示；UI 与 multica 一致（主人补充） |
| 2 | 7 与现有 6 示例关系 | 新建一体化插件 demo-showcase |
| 2 | 8 覆盖清单 | a–f、h 全选；g 选「page surface+实体表」 |
| 2 | 9 UI 一致性落点 | 主题 token + 对齐现有示例风格 |
| 2 | 10 hook 后端 | 仓库内附最小 Node 服务，本地豁免通道 |
| 2 | 11 环境 | README 附启用清单，不改默认 flag |
| 2 | 12 测试形态 | 跟随现有示例模式，不加 Playwright |
| 2 | 13 命名 | examples/plugins/demo-showcase，ai.multica.demo-showcase |
| 补充 | 流程 | PR 先主人审核，再复核/测试（主人指示） |
