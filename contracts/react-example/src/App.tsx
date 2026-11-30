import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { BadgeCheck, Briefcase, Moon, Plus, Search, Sun, Trash2, Users, Wallet } from "lucide-react";
import {
  Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Dialog, EmptyState, Input, Label, Select,
  Stat, Table, TableBody, TableCell, TableHead, TableHeader, TableRow, Tabs, TabsContent, TabsList, TabsTrigger, useToast,
} from "@/components/ui";
import { db } from "@/lib/db";
import { OverviewChart } from "./components/OverviewChart";
import { STAGES, type ActivityData, type Customer, type CustomerData, type Stage } from "./types";

const EMPTY_FORM = { name: "", company: "", value: "", stage: "lead" as Stage };
const stageOf = (value: Stage) => STAGES.find(s => s.value === value) ?? STAGES[0]!;

export default function App() {
  const toast = useToast();
  const [customers, setCustomers] = useState<Customer[]>([]);
  const [activityCount, setActivityCount] = useState(0);
  const [loading, setLoading] = useState(true);
  const [dark, setDark] = useState(false);
  const [query, setQuery] = useState("");
  const [stage, setStage] = useState<"all" | Stage>("all");
  const [form, setForm] = useState(EMPTY_FORM);
  const [creating, setCreating] = useState(false);
  const [saving, setSaving] = useState(false);
  const [pendingDelete, setPendingDelete] = useState<Customer | null>(null);

  // Single source of truth: reload from db after every write.
  const reload = useCallback(async () => {
    const [list, activities] = await Promise.all([
      db.query<CustomerData>("customers", { sort: { created_at: "desc" } }),
      db.count<ActivityData>("activities"),
    ]);
    setCustomers(list);
    setActivityCount(activities);
  }, []);

  useEffect(() => {
    reload()
      .catch(e => toast.error("加载失败", String((e as Error).message)))
      .finally(() => setLoading(false));
  }, [reload, toast]); // both stable: no render loop

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
  }, [dark]);

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    return customers.filter(c => (stage === "all" || c.stage === stage) && (!q || `${c.name}${c.company}`.toLowerCase().includes(q)));
  }, [customers, query, stage]);

  const open = customers.filter(c => c.stage !== "won");
  const won = customers.length - open.length;
  const pipeline = open.reduce((sum, c) => sum + c.value, 0);
  const rate = customers.length ? Math.round((won / customers.length) * 100) : 0;

  async function createCustomer(e: FormEvent) {
    e.preventDefault();
    const name = form.name.trim();
    if (!name) return;
    const value = form.value.trim() === "" ? 0 : Number(form.value);
    if (!Number.isFinite(value) || value < 0) {
      toast.error("请输入有效金额");
      return;
    }
    setSaving(true);
    try {
      await db.add<CustomerData>("customers", { name, company: form.company.trim(), stage: form.stage, value });
      await reload();
      setForm(EMPTY_FORM);
      setCreating(false);
      toast.success("客户已添加", name);
    } catch (err) {
      toast.error("添加失败", String((err as Error).message));
    } finally {
      setSaving(false);
    }
  }

  // Cross-collection write: stage change + activity log commit atomically.
  async function markWon(c: Customer) {
    try {
      await db.batch([
        { op: "update", collection: "customers", id: c.id, data: { stage: "won" } },
        { op: "add", collection: "activities", data: { customer_id: c.id, note: `签约 ¥${c.value}` } },
      ]);
      await reload();
      toast.success("已签约", c.name);
    } catch (err) {
      toast.error("操作失败", String((err as Error).message));
    }
  }

  async function confirmDelete() {
    if (!pendingDelete) return;
    try {
      await db.remove("customers", pendingDelete.id);
      setPendingDelete(null);
      await reload();
      toast("客户已删除");
    } catch (err) {
      toast.error("删除失败", String((err as Error).message));
    }
  }

  return (
    <div className="min-h-screen bg-background text-foreground">
      <header className="sticky top-0 z-10 border-b border-border bg-background/80 backdrop-blur">
        <div className="mx-auto flex max-w-6xl items-center justify-between gap-4 px-6 py-4">
          <div className="flex items-center gap-3">
            <div className="flex size-9 items-center justify-center rounded-xl bg-primary text-primary-foreground shadow-sm">
              <Briefcase className="size-5" />
            </div>
            <div>
              <h1 className="text-lg font-semibold tracking-tight" data-testid="app-title">客户跟进</h1>
              <p className="text-xs text-muted-foreground">管理线索、推进洽谈、记录签约</p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="icon" aria-label="切换主题" data-testid="theme-toggle" onClick={() => setDark(d => !d)}>
              {dark ? <Sun /> : <Moon />}
            </Button>
            <Button data-testid="customer-new" onClick={() => setCreating(true)}><Plus /> 新建客户</Button>
          </div>
        </div>
      </header>

      <main className="mx-auto flex max-w-6xl flex-col gap-6 px-6 py-8">
        <section className="grid gap-4 sm:grid-cols-3">
          <Stat title="客户总数" value={customers.length} valueTestId="stat-total" icon={<Users />} subtitle={`${activityCount} 条跟进记录`} />
          <Stat title="在途金额" value={`¥${pipeline.toLocaleString()}`} valueTestId="stat-pipeline" icon={<Wallet />} subtitle="线索 + 洽谈中" />
          <Stat title="已签约" value={won} valueTestId="stat-won" icon={<BadgeCheck />} trend={`${rate}%`} subtitle="签约转化率" />
        </section>

        <Tabs defaultValue="customers">
          <TabsList>
            <TabsTrigger value="customers" data-testid="tab-customers">客户</TabsTrigger>
            <TabsTrigger value="overview" data-testid="tab-overview">概览</TabsTrigger>
          </TabsList>

          <TabsContent value="customers">
            <Card>
              <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <CardTitle>客户列表</CardTitle>
                <div className="flex gap-2">
                  <div className="relative">
                    <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
                    <Input className="pl-9 sm:w-56" placeholder="搜索姓名或公司" value={query} onChange={e => setQuery(e.target.value)} data-testid="customer-search" />
                  </div>
                  <Select className="w-32" value={stage} onChange={e => setStage(e.target.value as "all" | Stage)} data-testid="stage-filter"
                    options={[{ value: "all", label: "全部阶段" }, ...STAGES]} />
                </div>
              </CardHeader>
              <CardContent>
                {loading ? (
                  <div className="flex flex-col gap-2" aria-busy="true">
                    {[0, 1, 2].map(i => <div key={i} className="h-11 animate-pulse rounded-lg bg-muted" />)}
                  </div>
                ) : visible.length === 0 ? (
                  <EmptyState icon={Users} data-testid="empty-state" title={customers.length ? "没有匹配的客户" : "还没有客户"}
                    description={customers.length ? "换个关键词或阶段试试。" : "点击「新建客户」录入第一条线索。"} />
                ) : (
                  <Table data-testid="customer-list">
                    <TableHeader>
                      <TableRow><TableHead>客户</TableHead><TableHead>阶段</TableHead><TableHead className="text-right">金额</TableHead><TableHead className="w-36" /></TableRow>
                    </TableHeader>
                    <TableBody>
                      {visible.map(c => (
                        <TableRow key={c.id} data-testid="customer-item">
                          <TableCell>
                            <div className="font-medium" data-testid="customer-name">{c.name}</div>
                            <div className="text-xs text-muted-foreground">{c.company || "—"}</div>
                          </TableCell>
                          <TableCell><Badge variant={stageOf(c.stage).tone} dot data-testid="customer-stage">{stageOf(c.stage).label}</Badge></TableCell>
                          <TableCell className="text-right tabular-nums">¥{c.value.toLocaleString()}</TableCell>
                          <TableCell className="text-right">
                            {c.stage !== "won" && <Button size="sm" variant="outline" data-testid="customer-win" onClick={() => markWon(c)}>签约</Button>}
                            <Button size="sm" variant="ghost" aria-label="删除" className="text-muted-foreground hover:text-danger" data-testid="customer-delete" onClick={() => setPendingDelete(c)}>
                              <Trash2 />
                            </Button>
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>
          </TabsContent>

          <TabsContent value="overview">
            <Card>
              <CardHeader>
                <CardTitle>各阶段金额</CardTitle>
                <CardDescription>按客户阶段汇总的合同金额</CardDescription>
              </CardHeader>
              <CardContent><OverviewChart customers={customers} /></CardContent>
            </Card>
          </TabsContent>
        </Tabs>
      </main>

      <Dialog open={creating} onClose={() => setCreating(false)} title="新建客户" data-testid="customer-dialog"
        footer={<>
          <Button variant="outline" onClick={() => setCreating(false)}>取消</Button>
          <Button type="submit" form="customer-form" loading={saving} disabled={!form.name.trim()} data-testid="customer-submit">保存</Button>
        </>}>
        <form id="customer-form" onSubmit={createCustomer} className="grid gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="c-name" required>姓名</Label>
            <Input id="c-name" autoFocus value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} data-testid="customer-name-input" />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="c-company">公司</Label>
            <Input id="c-company" value={form.company} onChange={e => setForm({ ...form, company: e.target.value })} data-testid="customer-company-input" />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="c-value">金额（元）</Label>
            <Input id="c-value" type="number" min={0} value={form.value} onChange={e => setForm({ ...form, value: e.target.value })} data-testid="customer-value-input" />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="c-stage">阶段</Label>
            <Select id="c-stage" value={form.stage} onChange={e => setForm({ ...form, stage: e.target.value as Stage })} options={STAGES} data-testid="customer-stage-select" />
          </div>
        </form>
      </Dialog>

      <Dialog open={pendingDelete !== null} onClose={() => setPendingDelete(null)} size="sm" title="删除客户？" data-testid="delete-dialog"
        description={pendingDelete ? `「${pendingDelete.name}」将被永久删除。` : undefined}
        footer={<>
          <Button variant="outline" onClick={() => setPendingDelete(null)}>取消</Button>
          <Button variant="danger" onClick={confirmDelete} data-testid="delete-confirm">删除</Button>
        </>} />
    </div>
  );
}
