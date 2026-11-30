# 步骤语言与定位契约（Planner 验收点 & 金标检查共用）

## 1. 模式区分
- 规划师模式（`testid_mode = true`）的 `target` 只能为 `{"testid": "x", "nth"?: n}`。`testid` 必须在规格书 `testids` 中声明，规格书最多声明 30 个。检查 ID 为 `A1`–`A6`，每个应用最多 6 条检查，每条最多 12 步。一次 `small_edit` 最多声明 6 个 `new_testids`，编辑后的总数仍受 30 个的限制。
- 金标模式（`testid_mode = false`）：禁止使用 `testid`，只能按语义字段定位（`role`、`text`、`placeholder`、`label`、`nth`、`any_of`）；检查 ID 为 `G1`–`G9`；每条最多 10 步；每轮 1–4 条检查。

## 2. 元素定位 `target`
组合多个字段时必须同时满足：
- `testid`：仅规划师模式可用，按 `[data-testid="x"]` 查找。
- `role`：取值必须为以下 8 种之一：
  - `button`：`<button>`、`input[type=button|submit]`、`[role=button]`
  - `textbox`：未写 `type` 的 `input`，或 `type` 为 `text|search|email|tel|url|password` 的 `input`，以及 `textarea`、`[contenteditable=true]`
  - `number`：`input[type=number]`
  - `date`：`input[type=date|datetime-local|time]`
  - `select`：`<select>`
  - `checkbox`：`input[type=checkbox|radio]`
  - `link`：`a[href]`
  - `any`：任意元素
- `text`：字符串或字符串数组（命中任意一个即可）。匹配规则：去首尾空白、连续空白压成单空格、忽略大小写后判断是否包含。
  - 对 `button` 和 `link`：分别检查 `innerText`、`value`、`aria-label`、`title` 四个字段，**任意一个字段**按上述规则包含目标即算命中（不可只取第一个非空字段）。
  - 对 `any`：只返回「最深的命中元素」（自身可见文字包含目标，但其所有子元素均不包含）。
- `placeholder`：`placeholder` 属性包含该字符串。
- `label`：找到 `innerText` 包含该字符串的 `<label>`，取其 `label.control`（覆盖 `for=` 与嵌套写法）。
- `nth`：所有命中元素中按文档顺序取第 `nth` 个，默认 `0`。
- `any_of`：`simpleTarget` 数组（2–4 个），按顺序尝试，取第一个命中元素的 target；不可与其他字段同级并存。

### 可见性与重试等待
- 只匹配可见元素：`getBoundingClientRect()` 宽和高均 `> 0`，且 `getComputedStyle().visibility !== "hidden"`。
- 找不到元素时每 `50ms` 重试一次，最多等 `1000ms`，仍找不到才判失败（`expect_not_exists` 除外：找不到立刻通过，不等待）。

## 3. 18 个 `op`（全集）

### 动作类（9 个）
- `fill` `{target, value: string}`：用原生 value setter 赋值，派发 `input` 与 `change` 事件（`bubbles: true`）。
- `select` `{target, value: string}`：先找文字或 value 完全相等的 `option`，找不到再找包含的，选中后派发 `change`。
- `check` `{target}`：未勾选时 `click()` 一次。
- `click` `{target}`：先 `scrollIntoView()`，再 `el.click()`。
- `press_enter` `{target}`：依次派发 `keydown`、`keypress`、`keyup`（`key: "Enter"`）；若 `keydown` 未 `preventDefault` 且在 `form` 内，调用 `form.requestSubmit()`。
- `wait` `{ms: 50..2000}`：等待指定毫秒。
- `reload` `{}`：由外层壳页销毁旧 iframe，用同一 `html` 和 `app_id` 重建新 iframe，等 `onload` + 探针 `boot` + 稳定状态后继续下一步。
- `snapshot_count` `{name, target}`：在外层记录当前命中元素个数。
- `snapshot_text` `{name, target?}`：在外层记录压缩空白后的 `innerText`（省略 `target` 时取 `body`）。

### 断言类（9 个）
- `expect_exists` `{target}`
- `expect_not_exists` `{target}`（立刻判断，不等待 1000ms）
- `expect_text` `{value: string | string[], target?}`（规划师模式必须指定 `target`，金标模式省略时检查 `body`）
- `expect_no_text` `{value: string, target?}`（规划师模式必须指定 `target`，金标模式省略时检查 `body`）
- `expect_count` `{target, eq: int}`
- `expect_count_delta` `{target, from: name, delta: int}`（在外层做差）
- `expect_text_changed` `{from: name, target?}`
- `expect_visible_text_min` `{chars: int}`（`body` 去空白后可见字符数 ≥ `chars`）
- `expect_no_error` `{}`（当前 iframe 加载至今无运行时错误）

## 4. 每一步之后的统一规则
1. 等待「稳定」：`window.__atomsPending === 0` 且 DOM 连续 `300ms` 无变化（`MutationObserver`），最多等 `1000ms`（加载阶段最多等 `2000ms`）。
2. 该步期间只要出现新的运行时错误，即判失败：`运行时报错：<msg> @L<line>`。
3. 若 iframe 意外重载（典型原因：`form` 未 `preventDefault`），判失败：`页面发生跳转（form 可能未 preventDefault）`。

## 5. 数据隔离与语义校验规则
- 每条检查在新建 iframe 与独立空 `app_id` 下运行，不能依赖预存数据，所需数据须自行构造。
- 语义规则（`cmd/eval validate` 强制校验）：
  1. `expect_count_delta` 与 `expect_text_changed` 的 `from` 必须在同一条检查更早的步骤中被 `snapshot_count` / `snapshot_text` 定义过；
  2. 同一个 `turn` 内，各条检查的 `id` 不可重复。

## 6. 金标用例编写规则（Worker B 必守）
1. 金标检查依赖的每一个文字都必须在 `message` 中原样出现，或用 `text` 数组列全常见同义词（如 `["添加","新增","记一笔"]`）。
2. 不断言绝对条数（应用可能自带示例数据），用唯一标记串（如 `"金标Q7"`）配合 `expect_count`，或用 `snapshot_count` + `expect_count_delta`。
3. 计时类应用（如番茄钟）：省略 `target` 对整个 `body` 做 `snapshot_text`，点「开始」→ `wait 1500` → `expect_text_changed`。
4. 游戏类应用：选「点击产生确定状态变化」的玩法（如井字棋点格子出现 X），不选强随机或键盘手感类玩法。
5. 第 10 题模糊需求「做个网站」：第 1 轮 `expect_route` 写 `["clarify"]`，金标只写 `expect_no_error` 与 `expect_visible_text_min: 50`。
6. 每题 2 轮；第 2 轮根据改动性质合理填写 `expect_route`（小改 `["small_edit"]`、加字段/页面 `["big_edit"]`、边界情况 `["small_edit","big_edit"]`）。
