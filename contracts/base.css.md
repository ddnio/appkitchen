# base.css 精确类名清单（共 48 个类）

> 壳页在 `<head>` 后自动内联注入，工程师系统提示词中须附本清单（每类配一句说明），工程师仅可使用本清单类名 + 自定义 `<style>`，严禁引入外部 CSS/CDN。

## CSS 变量（`:root` 浅色；`body.theme-dark` 深色覆盖）
- `--primary: #2563eb`
- `--success: #16a34a`
- `--danger: #dc2626`
- `--warn: #d97706`
- `--bg: #f8fafc`
- `--card: #ffffff`
- `--text: #0f172a`
- `--muted: #64748b`
- `--border: #e2e8f0`
- `--radius: 10px`

## 元素默认样式
- `* { box-sizing: border-box; }`
- `body`：`font-family: system-ui, -apple-system, "PingFang SC", "Microsoft YaHei", sans-serif; background: var(--bg); color: var(--text); line-height: 1.6;`
- `h1`–`h3`：合理上下间距与字重
- `button, input, select, textarea`：继承字体
- `a`：颜色使用 `var(--primary)`

## 布局类（9 个）
- `.container`：最大宽度 960px，水平居中，内边距 24px
- `.stack`：纵向 flex，间距 12px
- `.row`：横向 flex，间距 8px，垂直居中，允许换行
- `.between`：`justify-content: space-between`
- `.grow`：`flex: 1`
- `.grid-2`：2 列网格（屏幕宽 <640px 变单列）
- `.grid-3`：3 列网格（屏幕宽 <640px 变单列）
- `.divider`：1px 水平分割线（`var(--border)`）
- `.hidden`：`display: none !important`

## 文字类（8 个）
- `.title` `.subtitle` `.muted` `.text-sm` `.text-lg` `.bold` `.center` `.right`

## 组件类（30 个）
- 卡片：`.card`
- 按钮：`.btn` `.btn-primary` `.btn-success` `.btn-danger` `.btn-ghost` `.btn-sm` `.btn-block`
- 表单：`.input` `.select` `.textarea` `.checkbox` `.label` `.field`（label + 控件纵向排列）
- 列表与表格：`.list` `.list-item` `.table`
- 标签：`.badge` `.badge-success` `.badge-warn` `.badge-danger`
- 指标与空态：`.stat`（大号数字） `.stat-label` `.empty`（空状态提示）
- 选项卡：`.tabs` `.tab` `.active`
- 进度条：`.progress` `.progress-bar`

## 主题类（1 个）
- `.theme-dark`（加在 `body` 上切换深色主题）
