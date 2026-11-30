package design

import (
	"fmt"
	"strings"
)

// Archetype names.
const (
	DashboardSidebar = "dashboard-sidebar"
	ToolFocus        = "tool-focus"
	LandingSections  = "landing-sections"
	POSSplit         = "pos-split"
	TrackerList      = "tracker-list"
	BoardColumns     = "board-columns"
)

// DefaultArchetype backs a spec whose archetype is empty or unknown.
const DefaultArchetype = TrackerList

type archetype struct {
	name, summary, guide string
}

// Shared by every guide: brand block and empty-state rules.
const brandRules = `品牌区可用 spec.ui.icon、应用名和 spec.ui.tagline 建立识别。根据场景安排首屏的内容和视觉重点。
空库时可用 EmptyState 给出与任务相关的下一步提示，首屏的 dynamic:false testid 始终存在。`

var archetypes = []archetype{
	{DashboardSidebar, "左侧导航 + 顶部统计 + 主内容区；适合 CRM、后台、多模块管理", `整体：<div className="min-h-screen bg-background md:grid md:grid-cols-[15rem_1fr]">
侧栏 <aside className="hidden md:flex md:flex-col border-r border-border bg-card">：
  - 顶部品牌区（p-4，h-16 与主区页眉等高）；
  - <nav> 竖排导航项（Button variant="ghost" justify-start，当前项 bg-muted text-foreground font-medium，图标在前）；
  - 底部放主题切换或用户信息，mt-auto。
移动端：侧栏隐藏，页眉左侧放品牌，导航改为页眉下方的 Tabs（横向可滚动 overflow-x-auto）。
主区 <main className="min-w-0">：
  - 页眉 h-16 px-4 md:px-8 flex items-center justify-between border-b border-border bg-background/80 backdrop-blur sticky top-0 z-10：
    主区页眉可呈现当前模块的标题、状态和直接相关的动作。
  - 内容 <div className="p-4 md:p-8 space-y-6 max-w-7xl">：
    1) 统计行 grid gap-4 sm:grid-cols-2 lg:grid-cols-4，用 Stat 卡片（数字由记录派生，valueTestId 对应 spec）；
    2) 主体 grid gap-6 lg:grid-cols-3：lg:col-span-2 放主表格/列表 Card（CardHeader 内放搜索与筛选），右列放图表 Card 或最近动态；
    3) 次要模块放在 Tabs 内时，dynamic:false 的 testid 必须在默认激活的 Tab。
模块切换用 state（const [view, setView] = useState<View>("overview")），不要用路由库。
表格行操作放最后一列，右对齐，图标按钮带 aria-label。
骨架：
<div className="min-h-screen bg-background md:grid md:grid-cols-[15rem_1fr]">
  <aside className="hidden md:flex md:flex-col border-r border-border bg-card">{brand}{nav}{footer}</aside>
  <main className="min-w-0">
    <header className="sticky top-0 z-10 h-16 ...">{title}{actions}</header>
    <div className="p-4 md:p-8 space-y-6 max-w-7xl">
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">{stats}</div>
      <div className="grid gap-6 lg:grid-cols-3"><Card className="lg:col-span-2">{table}</Card><Card>{chart}</Card></div>
    </div>
  </main>
</div>
`},
	{ToolFocus, "单一核心工具居中；适合计算器、转换器、生成器、计时器", `整体：<div className="min-h-screen bg-background">，内容 <main className="mx-auto max-w-3xl px-4 py-8 md:py-14 space-y-8">。
页眉：可结合工具名称、简短说明和必要的全局控件。若任务本身简单，可将标题融入工具区。
核心工具卡片 <Card className="shadow-md">：
  - 输入区：Label + Input/Select 纵向堆叠或 grid gap-4 sm:grid-cols-2；单位、提示用 text-xs text-muted-foreground；
  - 主操作按钮占满宽度或右对齐，size="lg"，type="submit" 绑定表单；
  - 结果区紧贴输入下方：大号结果数字（text-4xl font-semibold tabular-nums text-primary）+ 解释文字，
    结果为空时显示占位说明，不显示 0 或假数字。
次级区（可选）：历史记录 / 已保存方案列表，Card 内 divide-y 的紧凑列表，空库时 EmptyState。
需要多种模式时用 Tabs 放在卡片顶部（TabsList 全宽），不要拆成多个页面。
移动端：优先让输入、主操作和结果易于连续使用。
键盘：Enter 提交，结果更新后用 aria-live="polite" 区域播报。
骨架：
<div className="min-h-screen bg-background">
  <header className="mx-auto max-w-3xl px-4 h-16 flex items-center justify-between">{brand}{themeToggle}</header>
  <main className="mx-auto max-w-3xl px-4 pb-14 space-y-8">
    <div>{heading}{lead}</div>
    <Card className="shadow-md"><form onSubmit={run}>{inputs}{submit}</form>{result}</Card>
    <Card>{history}</Card>
  </main>
</div>
`},
	{LandingSections, "纵向分段的单页；适合活动页、作品集、品牌介绍、报名页", `整体：<div className="min-h-screen bg-background">，分段 <section id="..."> 纵向排列，每段 py-16 md:py-24，内容 mx-auto max-w-6xl px-4。
页眉 sticky top-0 z-20 bg-background/80 backdrop-blur border-b border-border h-16：
  页眉可放品牌、站内锚点和对应报名或联系任务的动作。
1) 首屏：用标题、关键信息和主操作组织内容。可选单栏或分栏，配合领域相关的图像、日程、作品或交互预览。图片失败时保持版面可用。
2) 特性区：grid gap-6 sm:grid-cols-2 lg:grid-cols-3，每项 Card：图标方块 + 标题 + 两行说明。
3) 数据驱动区：来自 db 的内容（作品、日程、评价、名单），Card 网格或时间线；空库时 EmptyState。
4) 行动区：报名/留言表单 Card（max-w-xl mx-auto），提交写入 db 并 toast 反馈；
5) 页脚：border-t border-border py-8 text-sm text-muted-foreground，品牌名 + 一句话。
交替背景：偶数段用 bg-muted/40 区分节奏，避免整页同色。
锚点平滑滚动由平台处理，不要手写 scrollIntoView 劫持链接。
骨架：
<div className="min-h-screen bg-background">
  <header className="sticky top-0 z-20 h-16 ...">{brand}<nav>{anchors}</nav>{cta}</header>
  <section id="hero" className="py-16 md:py-24"><div className="mx-auto max-w-6xl px-4 grid gap-10 md:grid-cols-2">…</div></section>
  <section id="features" className="py-16 bg-muted/40">…</section>
  <section id="list" className="py-16">{dbCards}</section>
  <section id="join" className="py-16 bg-muted/40"><Card className="max-w-xl mx-auto">{form}</Card></section>
  <footer className="border-t border-border py-8">…</footer>
</div>
`},
	{POSSplit, "左侧商品/目录网格 + 右侧固定订单栏；适合收银、点单、购物车、报价", `整体：<div className="h-screen flex flex-col bg-background">，页眉 h-14 shrink-0 border-b border-border px-4 flex items-center justify-between。
页眉：可展示门店、班次和常用管理入口，按收银流程组织信息。
主体 <div className="flex-1 min-h-0 grid lg:grid-cols-[1fr_24rem]">：
左栏（目录）<section className="min-h-0 overflow-y-auto p-4 space-y-4">：
  - 顶部：搜索 Input + 分类 Tabs 或分类 Button 组（横向 overflow-x-auto，当前分类 variant="primary"，其余 variant="outline"）；
  - 商品网格 grid gap-3 grid-cols-2 sm:grid-cols-3 xl:grid-cols-4；
    可用带 button 语义的商品卡片呈现名称、场景所用币种的价格和库存状态；
    售罄时 disabled 并降低不透明度。
右栏（订单）<aside className="min-h-0 flex flex-col border-t lg:border-t-0 lg:border-l border-border bg-card">：
  - 标题行：订单标题 + 件数 Badge + 清空按钮（ghost）；
  - 订单行列表 flex-1 overflow-y-auto divide-y：名称、单价、数量步进（− 数量 +，图标按钮带 aria-label）、小计；
    空订单显示 EmptyState（“点击左侧商品加入订单”）；
  - 底部固定结算区 border-t p-4 space-y-3：小计/优惠/合计（合计 text-2xl font-semibold text-primary），
    结算 Button size="lg" className="w-full"，结账与扣库存必须 db.batch 原子提交。
移动端：单列，订单栏在目录下方；可在页面底部放一个 sticky 合计条跳到订单区。
最近订单/流水用 Dialog 或页面底部的 Card 列表展示，不挤占收银主界面。
骨架：
<div className="h-screen flex flex-col bg-background">
  <header className="h-14 shrink-0 border-b border-border px-4 flex items-center justify-between">{brand}{context}{actions}</header>
  <div className="flex-1 min-h-0 grid lg:grid-cols-[1fr_24rem]">
    <section className="min-h-0 overflow-y-auto p-4 space-y-4">{search}{categories}<div className="grid gap-3 grid-cols-2 sm:grid-cols-3 xl:grid-cols-4">{products}</div></section>
    <aside className="min-h-0 flex flex-col border-l border-border bg-card">{orderHeader}<div className="flex-1 overflow-y-auto divide-y">{lines}</div>{checkout}</aside>
  </div>
</div>
`},
	{TrackerList, "录入表单 + 汇总 + 记录列表；适合打卡、记账、待办、日志、库存流水", `整体：<div className="min-h-screen bg-background">，内容 <main className="mx-auto max-w-5xl px-4 py-6 md:py-10 space-y-6">。
页眉：品牌区居左；右侧主题切换。页面主体已直接展示录入表单，页眉不放重复的“新增”按钮。
1) 汇总行 grid gap-4 grid-cols-2 md:grid-cols-4：Stat（今日/本周/总计/完成率等），数字由记录派生；
   可选 Progress 显示目标进度。
2) 主体 grid gap-6 lg:grid-cols-[22rem_1fr] items-start：
   左列：录入 Card（lg:sticky lg:top-6）——标题 + 说明，表单字段纵向堆叠（Label 在上），提交 Button 全宽 type="submit"；
   右列：记录 Card——CardHeader 内放筛选（Tabs：全部/进行中/已完成，或日期范围 Select）与搜索；
         列表用 divide-y 的行或 Table：主文本 + 次要信息（日期、分类 Badge）+ 右侧数值（tabular-nums）+ 行内操作；
         按日期分组时组标题用 text-xs uppercase tracking-wide text-muted-foreground。
3) 趋势区（可选）：Card 内 recharts 折线/柱状图（h-64），按日期聚合真实记录；记录不足时显示提示而不是空坐标轴。
完成/勾选类操作即时反馈：乐观更新可省略，写入成功后 reload 并 toast。
删除用 Dialog 二次确认；行内按钮用 ghost 图标按钮，hover 才显眼。
移动端：表单在上、列表在下，汇总行两列。
骨架：
<div className="min-h-screen bg-background">
  <header className="mx-auto max-w-5xl px-4 h-16 flex items-center justify-between">{brand}{themeToggle}</header>
  <main className="mx-auto max-w-5xl px-4 pb-10 space-y-6">
    <div className="grid gap-4 grid-cols-2 md:grid-cols-4">{stats}</div>
    <div className="grid gap-6 lg:grid-cols-[22rem_1fr] items-start">
      <Card className="lg:sticky lg:top-6"><form onSubmit={add}>{fields}{submit}</form></Card>
      <Card><CardHeader>{filters}</CardHeader><CardContent className="divide-y">{rows}</CardContent></Card>
    </div>
    <Card>{trendChart}</Card>
  </main>
</div>
`},
	{BoardColumns, "多列看板；适合任务看板、招聘流程、销售管道、内容排期", `整体：<div className="h-screen flex flex-col bg-background">。
页眉 h-16 shrink-0 border-b border-border px-4 md:px-6 flex items-center justify-between：
  可将品牌、搜索、筛选与新建动作组织成适合看板任务的工具栏。
统计条（可选）：页眉下 px-4 md:px-6 py-3 flex gap-6 text-sm，每列数量与总金额/总工时，text-muted-foreground + 数字 font-semibold。
看板 <div className="flex-1 min-h-0 overflow-x-auto"><div className="flex gap-4 p-4 md:p-6 h-full min-w-max">：
  每列 <section className="w-72 shrink-0 flex flex-col rounded-xl bg-muted/50 border border-border">：
  - 列头 px-3 py-2.5 flex items-center justify-between：彩色小圆点（bg-primary 或 text-success|warning|info 对应状态）+ 列名 + 数量 Badge；
  - 卡片区 flex-1 overflow-y-auto p-2 space-y-2；
    卡片 Card className="p-3 shadow-xs hover:shadow-md transition"：标题（font-medium line-clamp-2）、
    元信息行（截止日、负责人缩写头像、优先级 Badge），底部行内操作（左移/右移按钮，图标带 aria-label）；
  - 空列显示虚线框提示（border-dashed rounded-lg p-4 text-center text-sm text-muted-foreground）。
列的定义来自固定的状态数组（const COLUMNS = [...] as const），卡片按 status 字段分组；
移动卡片 = db.update 状态字段（涉及日志时 db.batch），成功后 reload。不要引入拖拽库；可用按钮或 Select 切换状态。
卡片详情/编辑用 Dialog；删除二次确认。
移动端：看板保持横向滚动，列宽 w-[85vw] sm:w-72，页眉的搜索筛选收进一个“筛选” Dialog。
骨架：
<div className="h-screen flex flex-col bg-background">
  <header className="h-16 shrink-0 border-b border-border px-4 md:px-6 flex items-center justify-between">{brand}{filters}{newCard}</header>
  <div className="flex-1 min-h-0 overflow-x-auto">
    <div className="flex gap-4 p-4 md:p-6 h-full min-w-max">
      {COLUMNS.map(col => <section key={col.id} className="w-72 shrink-0 flex flex-col rounded-xl bg-muted/50 border border-border">{head}<div className="flex-1 overflow-y-auto p-2 space-y-2">{cards}</div></section>)}
    </div>
  </div>
</div>
`},
}

var archetypeIndex = func() map[string]int {
	index := make(map[string]int, len(archetypes))
	for i, a := range archetypes {
		index[a.name] = i
	}
	return index
}()

// Archetypes returns the archetype names in catalog order.
func Archetypes() []string {
	names := make([]string, len(archetypes))
	for i, a := range archetypes {
		names[i] = a.name
	}
	return names
}

// ValidArchetype reports whether name is a known archetype.
func ValidArchetype(name string) bool {
	_, ok := archetypeIndex[name]
	return ok
}

// ArchetypeGuide returns the structural layout guide for one archetype, or "" if unknown.
func ArchetypeGuide(name string) string {
	i, ok := archetypeIndex[name]
	if !ok {
		return ""
	}
	return "以下是可调整的布局示例。根据当前领域、内容和主要操作选择合适的结构。\n" + archetypes[i].guide + brandRules
}

// ArchetypeCatalog describes the archetypes for the planner prompt, one per line.
func ArchetypeCatalog() string {
	var b strings.Builder
	for _, a := range archetypes {
		fmt.Fprintf(&b, "- %s：%s\n", a.name, a.summary)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
