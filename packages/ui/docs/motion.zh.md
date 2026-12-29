# 动效

时长和曲线从 `@multica/ui/lib/motion` 导入。

## 使用规则

动效在变化发生的地方交代变化：选中项去了哪里，什么打开了，什么被移除了，下方内容为什么移动。凡是响应用户操作或实时数据、改变布局的交互，默认都要有动效；只是「能用」的功能还没做完。

| Token | 取值 | 用途 |
| --- | --- | --- |
| `UI_MOTION_DURATION.micro` / `duration-100` / `--duration-ui-micro` | 100ms | 退场、悬停和按压反馈 |
| `UI_MOTION_DURATION.fast` / `duration-150` / `--duration-ui-fast` | 150ms | 进场、增删行、图标切换、紧凑收起 |
| `UI_MOTION_DURATION.standard` / `duration-200` / `--duration-ui-standard` | 200ms | 指示器、展开折叠、侧栏/抽屉、容器尺寸变化 |
| `UI_MOTION_DURATION.narrative` / `duration-260` / `--duration-ui-narrative` | 260ms | 智能体工具调用折叠与审批结算变形 |
| `UI_EASE_OUT` / `UI_EASE_OUT_CSS` | `cubic-bezier(0.23, 1, 0.32, 1)` | 进场、移动和尺寸变化 |
| `UI_EASE_IN` / `UI_EASE_IN_CSS` | `cubic-bezier(0.4, 0, 1, 1)` | 退场 |
| `UI_EASE_SPRING_CSS` / `ease-ui-spring` | `cubic-bezier(0.34, 1.56, 0.64, 1)` | 仅用于微确认弹起，不用于大面积布局 |

- 工作台界面动效不超过 200ms；260ms 的 `narrative` 档仅用于智能体过程与审批结算态。退场比进场短。
- 不阻塞输入。动画过程中的点击按终点状态生效，动画从当前位置转向新目标。
- 在 Tailwind class 中写成 `ease-ui-out` / `ease-ui-in` / `ease-ui-spring` 与四档数字时长（`duration-0` / `duration-100` / `duration-150` / `duration-200` / `duration-260`）；在 CSS 样式表中引用 `--duration-ui-*` 与 `--ease-ui-*`（定义在 `packages/ui/styles/tokens.css`）；在 JavaScript 中使用 `UI_MOTION_DURATION` 与 `UI_EASE_*` 常量。CI 中的 `pnpm check:ui-motion` 会自动校验 `packages/ui`、`packages/views`、`apps/web` 与 `apps/desktop` 中的 Tailwind 时长与缓动类名（含 `duration-*`、`ease-*`、任意值 `ease-[...]` 及 `[transition:...]` / `[animation:...]` 简写；CSS 文件与 JS 常量通过评审与 `packages/ui/lib/motion.ts` 约束）。
- Tailwind v4 中，`translate-*`、`scale-*` 和 `rotate-*` 写的是独立的 `translate`、`scale`、`rotate` 属性，不是 `transform`。手写过渡时要写出这些属性名，比如 `transition-[translate,opacity]`；写成 `transition-[transform,opacity]` 时它们会直接跳变。`transition` 和 `transition-transform` 已经包含这四个属性。3D 的 `rotate-x/y/z-*` 仍然走 `transform`。`pnpm check:ui-transitions` 会报出这类写错。

## 按交互类型的规则

### 浮层

Dialog、AlertDialog、Sheet、Popover、DropdownMenu、ContextMenu、Select、HoverCard、Tooltip。

- 进场：淡入，并朝触发元素从 95% 缩放到 100%（Sheet 从所在边滑入），100–150ms，`UI_EASE_OUT`。退场反向，时长不超过进场。
- 直接使用 `packages/ui/components/ui/` 中的组件。Dialog、AlertDialog、Sheet、Popover、DropdownMenu、ContextMenu、Select、HoverCard 与 Tooltip 均采用可随时打断的 `data-starting-style` / `data-ending-style` 过渡；需要动态缩放尺寸的弹窗在 `DialogContent` 传 `animateSize`，不要在调用处覆盖浮层动画。DropdownMenu、ContextMenu、Select 与共享属性选择器 `PickerPanel` 内置 `MenuHighlight` 悬停/键盘滑行高亮。
- 退场结束前保持内容挂载。不要用 `{open && …}` 包住弹层内容，也不要在关闭时卸载根组件；Base UI 的 Portal 会在退场后卸载。一次只渲染一个弹窗的宿主，要保留上一个弹窗及其数据，直到 `onOpenChangeComplete(false)`。
- 退场期间，内容和数据也要保持不变。`open` 在退场第一帧就变为 false：不要把它传给数据 hook、查询的 `enabled` 或会重置状态的 effect，否则列表会被清空，面板在淡出过程中变矮。`open` 只用来停掉输入，比如键盘监听。`packages/views/search/search-command.tsx` 中的命令面板调用 `useRootModel(…, { active: true })`，由 Portal 在退场后卸载它。
- 指针扫过工具栏时立即打开或切换的 Tooltip 通过归零时长跳过过渡（`data-[instant]:duration-0!`），避免相邻提示条重叠。不要在退场过渡播放中移除过渡（在可能于退场中途生效的状态上用 `transition-none`）：Base UI 会因此永远不卸载弹层，弹层一直留在屏幕上。

### 展开折叠

区块、树节点、详情展开、「显示更多」、行内提示。

- 高度和透明度一起过渡，150–200ms，`UI_EASE_OUT`。下方内容跟着移动，不跳变。
- 用同样的时长把一个 `ChevronRight` 旋转 90°，不要切换两个图标。
- 在 Base UI 的 `Collapsible` 里，使用 `CollapsibleContent`：Issue 侧栏的各个区块、聊天里的工具调用行、对话框里的区块。`Collapsible` 会把触发按钮的 `aria-expanded` 和 `aria-controls` 关联到它。
- 由 `open` prop 控制、没有 `Collapsible` 的区块，使用 `PanelDisclosure`，左侧面板和对象页都是这样用的：`PanelSection`、`work-tree.tsx` 和 `views-section.tsx` 中的树节点、`object-page.tsx` 中的分组。退场中的内容会设为 `inert`；开启减少动态效果时，同一帧内卸载。
- 两者在收起后都会卸载内容，收起的列表会释放它的查询；内容会订阅数据的面板，不要传 `keepMounted` 或 `hiddenUntilFound`。两者都只在高度变化时裁切：静止的区块不能裁掉行的焦点描边。
- 内部没有可聚焦元素的条件内容（比如行内提示），用 `grid-rows-[0fr]` → `grid-rows-[1fr]` 过渡，参考 `packages/views/modals/create-issue.tsx` 中的 `CreateRunHint`。它内层的 `overflow-hidden` 在静止时也会裁切。

### 列表增删行

归档、完成、延后、新通知、新运行。

- 移除的行收起高度、外边距和透明度，150ms，`UI_EASE_OUT`，放在 `AnimatePresence initial={false}` 中。下方的行补上空位，不跳变。
- 用户刚添加或实时到达的行淡入，最多向上移动 4px，150ms。
- 首次渲染的行，以及虚拟列表滚动时挂载的行，一律不加动效。

### 拖拽

在看板、列表和泳道之间移动 Issue。

- 拖拽过程中，浮层用 `ISSUE_DRAG_OVERLAY_CLASS` 抬起：倾斜 1°，放大到 101%，带阴影。它跟随指针，不加缓动。
- 放下时，`createIssueDropAnimation` 让浮层滑入新位置并摆正，170ms，`UI_EASE_OUT`。浮层落定前，目标位置用 `visibility` 隐藏；用 `opacity` 隐藏会触发该位置自身的透明度过渡，造成闪烁。
- 取消的拖拽、被拦截的拖拽（工作流阻止或交接、归档状态、按排序锁定视图中的无效移动），以及开启减少动态效果时的任何拖拽，都跳过滑入。在 `onDragStart` 中清除传给 `createIssueDropAnimation` 的 ref，移动没有生效时在 `onDragEnd` 或 `onDragCancel` 中设置它。

### 内容切换

标签、视图、改变列表的筛选、详情面板的上一项和下一项。

- 旧内容淡出（100ms，`UI_EASE_IN`），新内容再淡入（150ms，`UI_EASE_OUT`）。
- 新内容加载期间，容器保持原高度，加载完成后过渡到新高度（200ms）。不要先塌成 0 再撑开。
- 只有顺序有含义时才滑动，比如上一项和下一项：最多 12px，160ms（`.animate-inbox-enter-next` / `-prev`）。
- 加载占位使用 `.animate-skeleton`，前 200ms 不显示，数据很快到达时不会闪出骨架屏。

### 选中态指示器

标签和分段控件。

- 指示器从旧选项移到新选项，标签文字不动。使用共享控件（`Tabs`、`SegmentedToggle`）自带的指示器和过渡，不要在调用处自己做指示器。
- 切换时标签宽度会变的控件，不能用 layout 动画。比如关闭时只显示图标的标签，或 header 多出、少了一个按钮。layout 动画量到的是仍在移动的盒子，会冲过头。应在绘制前一次性量好每个部分的起点和终点，所有部分走同一条曲线；指示器用同一条曲线和时长，从当前位置直接过渡到新标签量好的终点。不要跟着移动中的盒子推算指示器：混合移动中的盒子，在新标签起点离终点较远时会冲过头。参考 `packages/views/inbox/components/inbox-tabs.tsx` 中的 `useTabSwitchMotion`。

### 状态与数值反馈

计数、进度、复制、发送/停止、保存状态、开关。

- 原地变化的数字使用 `NumberFlow`。
- 进度条和进度环过渡发生变化的属性（`transition-[width]`、`transition-[stroke-dashoffset]`），150–200ms。
- 确认操作的图标切换（复制 → 勾、发送 → 停止）交叉淡入并带轻微缩放，约 140ms；复制使用 `CopyCheckIcon`。
- 颜色和背景的状态变化使用 `transition-colors`。

## 交互保持完好

动画容器不能破坏里面的控件，动的时候不能，停下来之后也不能。

- 只在尺寸变化期间裁切。常驻的 `overflow-hidden` 会裁掉里面各行的焦点环、边框和拖放 ring。用 `packages/ui/hooks/use-presence-clip.ts` 中的 `usePresenceClip`（如 `CollapsibleSlot`、`ChatBarChip`）或 `packages/views/layout/panel-nav.tsx` 中的 `PanelDisclosure`，按展开完成与退场状态切换 `overflow-hidden`，并在块级容器上加 `flow-root`，确保打开稳定后彻底清除裁切、保留子元素边距且不阻断内部 `position: sticky`。不要使用 Motion 的 `transitionEnd: { overflow: "visible" }`：当 WAAPI 轨道（`opacity`）晚于 JS 轨道（`height: "auto"` / `width: "auto"`）结束时，`motion-dom` 不会触发重新渲染，导致 `overflow: hidden` 永久残留在 DOM 中（`pnpm check:ui-motion` 会直接拦截 `transitionEnd` 中的 `overflow`）。`CollapsibleContent` 已经只在高度变化期间裁切。本身就要裁切的容器，比如从边缘滑入的抽屉、带圆角的卡片，要把行放在它们自己的滚动区域里，并给焦点环留出空间。
- 正在退场的内容不接受点击，也不能获得焦点。在 `AnimatePresence` 渲染的组件中读取 `useIsPresent()`，给退场元素加 `inert={!isPresent}`。只加 `pointer-events-none` 时，Tab 仍然能落到它上面。`CollapsibleContent` 在折叠期间是 inert 的。
- motion 动画的尺寸，全程由 motion 接管。motion 把 `width` 和 `height` 写成内联样式，优先级高于同一属性的 Tailwind class，比如 `max-md:w-full`。尺寸随断点变化时，按断点选择 motion 的目标值（`useIsMobile()`），参考 `packages/views/common/task-transcript/agent-transcript-dialog.tsx` 中的 `StepInspectorDrawer`。
- 焦点环先要画得出来，才谈得上完整。在 Tailwind v4 中，`outline-none` 同时会把 `--tw-outline-style` 设为 `none`，而 `focus-visible:outline-2` 读取的正是这个变量，两者在同一个元素上什么都画不出来。要加上 `focus-visible:outline-solid`，参考 `packages/views/layout/panel-nav.tsx` 中的 `PANEL_ROW_CLASS`。画在 `::after` 上的焦点环（`focus-visible:after:outline-2`）不受影响，因为这个变量不继承。`pnpm check:ui-outlines` 会报出缺了样式的宽度写法。

## 减少动态效果

外观设置中的「减少动态效果」和系统的 `prefers-reduced-motion` 都表示瞬切：不移动，不做尺寸动画，也不用淡入淡出代替。

- 外观设置会把整个文档的 CSS 动画和过渡时长归零。系统设置只能通过媒体查询影响 CSS，所以每个 CSS 动画或过渡都要加 `motion-reduce:animate-none` 或 `motion-reduce:transition-none`。
- JavaScript 动效（motion/react、WAAPI）读取 `@multica/core/appearance` 的 `useReducedMotion()`，渲染之外用 `prefersReducedMotion()`，两者都覆盖这两个设置。任一设置开启时传 `duration: 0` 或跳过动画。motion 自带的 `useReducedMotion` 和单独的 `matchMedia` 判断只能看到系统设置。应用根部的 `MotionProvider` 会让 motion/react 在任一设置开启时跳过位移和布局动画，但透明度和颜色仍会过渡，所以上面的 `duration: 0` 仍然需要。
- 测试减少动态效果的分支：开启后，终点状态在同一帧出现。
- 这两条由检查兜底。`NO_SYSTEM_ONLY_REDUCED_MOTION` lint 规则拦截 `packages/views`、`apps/web` 和 `apps/desktop` 里的 `prefers-reduced-motion` 查询字符串。`packages/ui/styles/reduced-motion.test.ts` 读取 `packages/ui`、`packages/views`、`apps/desktop` 和 `apps/web`（营销站除外）里的全部样式文件，类只要启动了动画，同一文件里却没有 `@media (prefers-reduced-motion: reduce)` 规则把它停掉，测试就会失败；少数例外按「文件 + 类名」列在这个测试里，每条都写明原因。

## 不要加动效

以下场景保持瞬切：

- Desktop 标签正文切换（`tab-content.tsx`）。
- J/K 等高频键盘导航，比如在 `IssuePeek` 中逐个翻看 Issue。
- 虚拟列表在滚动或恢复历史时挂载的行。只有实时到达、或用户刚触发的内容可以加动效。
- 跟随指针的操作：拖拽调整面板尺寸（`data-sidebar-resizing`、`data-resizing`），以及画布的平移和缩放。

## 性能

- 在 Virtuoso 等虚拟列表中，只给实时到达或用户刚操作的行加动效，在行上用 WAAPI 播放一次（`useNewRunIds`、`useRunCommentMotion`）。不要用 Base UI 的 `Collapsible.Panel` 包住虚拟列表中的长内容。
- 动画期间不要每帧读布局：不要在 `onUpdate` 或 `requestAnimationFrame` 循环中调用 `getBoundingClientRect()`。在 layout effect 中量一次，然后在量好的值之间做动画。
- 优先使用 `transform` 和 `opacity`。只对尺寸真正变化的容器做宽高动画。
- 循环动效离开屏幕时暂停（`useRunAnimationVisibility`）。
- 运行期间常驻的转圈（agent 运行、检查进行中、等待中的运行时）使用 `Spinner`，图标不是 `Loader2` 时传 `icon`。Chromium 不会把 `<svg>` 上的 transform 动画交给合成器，图标上的 `animate-spin` 每帧都要重绘；`Spinner` 改为旋转外层 HTML 元素。只在按钮请求进行中短暂出现的转圈，可以继续在图标上用 `animate-spin`。
- 循环动画隐藏后要卸载。不要依赖 `transitionend` 来卸载：过渡根本没发生时不会触发该事件。

## 共享原语

| 需求 | 使用 | 位置 |
| --- | --- | --- |
| 时长和曲线 | `UI_MOTION_DURATION`、`UI_EASE_OUT`、`UI_EASE_IN`、`UI_INDICATOR_SPRING`、`UI_SPRING_SNAPPY`、`UI_SPRING_PANEL`、`UI_SPRING_GENTLE` | `packages/ui/lib/motion.ts` |
| `@multica/ui` 内的减少动态效果 | `ReducedMotionProvider`、`useUIReducedMotion`（由 `MotionProvider` 注入） | `packages/ui/lib/reduced-motion.tsx` |
| 浮层进退场 | 浮层组件；Dialog 的 `--dialog-*` token | `packages/ui/components/ui/`、`packages/ui/styles/tokens.css` |
| 菜单与属性选择器滑行高亮 | `MenuHighlight`（内置于 `DropdownMenu`、`ContextMenu`、`Select`、`PickerPanel`） | `packages/ui/components/ui/menu-highlight.tsx` |
| `Collapsible` 中的展开折叠 | `CollapsibleContent` | `packages/ui/components/ui/collapsible.tsx` |
| `Accordion` 中的展开折叠 | `AccordionPanel`（虚拟列表传 `maxTransitionHeight` 限制可视区高度） | `packages/ui/components/ui/accordion.tsx` |
| 平滑容器高度（多步弹窗、异步提示条） | `AnimatedHeight` | `packages/ui/components/ui/animated-height.tsx` |
| 由 `open` prop 控制的展开折叠（面板区块、树节点、对象页分组） | `PanelDisclosure` | `packages/views/layout/panel-nav.tsx` |
| Issue 拖拽抬起和放下落位（看板、列表、泳道） | `ISSUE_DRAG_OVERLAY_CLASS`、`createIssueDropAnimation` | `packages/views/issues/components/drag-drop-animation.ts` |
| 只在尺寸变化期间裁切、退场时不接受输入的 motion 容器 | `usePresenceClip`、`PanelDisclosure`、`CollapsibleSlot`、`ChatBarChip` | `packages/ui/hooks/use-presence-clip.ts`、`packages/views/layout/panel-nav.tsx`、`packages/views/chat/components/collapsible-slot.tsx`、`packages/views/chat/components/chat-bar.tsx` |
| 标签指示器 | `Tabs` | `packages/ui/components/ui/tabs.tsx` |
| 分段控件指示器 | `SegmentedToggle` | `packages/views/common/segmented-toggle.tsx` |
| motion/react 的减少动态效果 | `MotionProvider`（挂在 web 和桌面端根部） | `packages/views/common/motion-provider.tsx` |
| 标签名会展开收起的标签 | `useTabSwitchMotion` | `packages/views/inbox/components/inbox-tabs.tsx` |
| 加载期间保持高度的内容切换 | `InboxTabBody`（模式；出现第二个使用者时再抽成原语） | `packages/views/layout/panels/inbox-section.tsx` |
| 行退场收起 | Inbox 行的 `motion.li` 退场 | `packages/views/layout/panels/inbox-section.tsx` |
| 右侧栏展开收起 | `AnimatedRightSidebar` | `packages/views/layout/animated-right-sidebar.tsx` |
| 详情的上一项和下一项 | `.animate-inbox-enter-next`、`-prev`、`-fade` | `packages/ui/styles/base.css` |
| 虚拟列表中的实时到达 | `useNewRunIds`、`useRunCommentMotion`、`useRunDisclosureMotion` | `packages/views/issues/components/use-run-comment-motion.ts` |
| 变化的数字 | `NumberFlow` | `packages/ui/components/ui/number-flow.tsx` |
| 环形进度 | `ProgressRing` | `packages/ui/components/ui/progress-ring.tsx` |
| 复制确认 | `CopyCheckIcon` | `packages/ui/components/common/copy-check-icon.tsx` |
| 二元开关图标形变（固定、显隐、通知） | `PinToggleIcon`、`VisibilityToggleIcon`、`BellToggleIcon` | `packages/ui/components/common/toggle-icons.tsx` |
| 转圈图标 | `Spinner` | `packages/ui/components/ui/spinner.tsx` |
| 加载占位 | `.animate-skeleton` | `packages/ui/styles/base.css` |

新增原语时在表中加一行，并让上面的规则指向它。

## 验证

jsdom 没有布局，单元测试只能覆盖接线和减少动态效果的分支，测不了动画本身。静态截图也看不出跳变和冲过头。

在 jsdom 中测试 motion/react：

- 需要等动画结束的测试，用真实计时器配合 `waitFor`。Motion 的帧循环由整个测试文件共享：如果它第一次是在 `vi.useFakeTimers()` 下启动的，切回 `vi.useRealTimers()` 后仍会卡住，这个文件里之后的动画也都不会结束。假计时器只用于减少动态效果的分支，那里没有动画。
- `duration: 0` 的值在 Motion 的下一帧才写到元素的 style 上，不在同一次提交里。断言前先等一帧。
- jsdom 从不应用 `transitionEnd` 中的离散值，比如 `overflow`、`display`。这部分在真实应用里检查。

UI PR 只要包含改变尺寸、位置或显示内容的交互，就附上这段交互的 GIF，以及在真实应用中逐帧采样的结果。`scripts/motion/capture.mjs` 在 `make up` 环境中完成这两件事；`scripts/motion/inbox-tabs.mjs` 是可以照着写的完整场景：

```bash
make up C=api,web ARGS="--ephemeral"
make env-exec ARGS="-- node scripts/dev-fixtures.mjs sidebar"
make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/inbox-tabs.mjs --out ../motion"
```

场景在每个动画帧记录相关元素的位置和尺寸，默认检查：

- 指示器终点准确落在目标上，途中不冲过头（`landsOn`、`monotonic`）；
- 容器高度单向变化，并且分布在多帧中（`monotonic`、`animated`）；
- 下方区块不会跳开再跳回（`monotonic`）；
- 减少动态效果时，每个变化都在一帧内完成（`instant`）。

用 `delay()` 拖住标签或页面的首个请求，复现加载期间的表现。脚本开头的注释列出了选项和限制。
