import { useCallback, useEffect, useMemo, useState } from "react";
import { CheckCircle2, ListTodo, Moon, Sun, Timer } from "lucide-react";
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Progress, Stat, Tabs, TabsContent, TabsList, TabsTrigger, useToast } from "@/components/ui";
import { db } from "@/lib/db";
import { TaskBoard, type Priority, type Task } from "./components/TaskBoard";

const PRIORITIES: Priority[] = ["high", "medium", "low"];
const PRIORITY_LABEL: Record<Priority, string> = { high: "High", medium: "Medium", low: "Low" };

export default function App() {
  const toast = useToast();
  const [tasks, setTasks] = useState<Task[]>([]);
  const [loading, setLoading] = useState(true);
  const [dark, setDark] = useState(false);

  const reload = useCallback(async () => {
    const items = await db.query<Omit<Task, "id" | "created_at" | "updated_at">>("tasks", { sort: { created_at: "desc" } });
    setTasks(items);
  }, []);

  useEffect(() => {
    reload()
      .catch(error => toast.error("Could not load tasks", String(error?.message ?? error)))
      .finally(() => setLoading(false));
  }, [reload, toast]);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
  }, [dark]);

  const done = tasks.filter(t => t.status === "done").length;
  const open = tasks.length - done;
  const rate = tasks.length ? Math.round((done / tasks.length) * 100) : 0;

  const chartData = useMemo(
    () =>
      PRIORITIES.map(p => ({
        priority: PRIORITY_LABEL[p],
        open: tasks.filter(t => t.priority === p && t.status !== "done").length,
        done: tasks.filter(t => t.priority === p && t.status === "done").length,
      })),
    [tasks],
  );

  return (
    <div className="mx-auto flex min-h-screen max-w-5xl flex-col gap-6 px-4 py-8 sm:px-6">
      <header className="flex items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <div className="flex size-10 items-center justify-center rounded-xl bg-primary text-primary-foreground shadow-sm">
            <ListTodo className="size-5" />
          </div>
          <div>
            <h1 className="text-xl font-semibold tracking-tight" data-testid="app-title">
              Team Tasks
            </h1>
            <p className="text-sm text-muted-foreground">Plan, track and ship together.</p>
          </div>
        </div>
        <Button variant="ghost" size="icon" aria-label="Toggle theme" data-testid="theme-toggle" onClick={() => setDark(d => !d)}>
          {dark ? <Sun /> : <Moon />}
        </Button>
      </header>

      <section className="grid gap-4 sm:grid-cols-3">
        <Stat title="Total tasks" value={tasks.length} valueTestId="stat-total" icon={<ListTodo />} subtitle="All time" />
        <Stat title="Open" value={open} valueTestId="stat-open" icon={<Timer />} subtitle="Still in progress" />
        <Stat title="Completed" value={done} valueTestId="stat-done" icon={<CheckCircle2 />} trend={`${rate}%`} subtitle={<Progress value={rate} size="sm" tone="success" />} />
      </section>

      <Tabs defaultValue="board" data-testid="main-tabs">
        <TabsList>
          <TabsTrigger value="board" data-testid="tab-board">
            Board
          </TabsTrigger>
          <TabsTrigger value="insights" data-testid="tab-insights">
            Insights
          </TabsTrigger>
        </TabsList>

        <TabsContent value="board">
          <TaskBoard tasks={tasks} loading={loading} onChange={reload} />
        </TabsContent>

        <TabsContent value="insights">
          <Card>
            <CardHeader>
              <CardTitle>Tasks by priority</CardTitle>
              <CardDescription>Open vs. completed work in each priority bucket.</CardDescription>
            </CardHeader>
            <CardContent>
              <div className="h-64 w-full" data-testid="priority-chart">
                <ResponsiveContainer width="100%" height="100%" initialDimension={{ width: 600, height: 256 }}>
                  <BarChart data={chartData} margin={{ top: 8, right: 8, bottom: 0, left: -16 }}>
                    <CartesianGrid vertical={false} stroke="var(--color-border)" />
                    <XAxis dataKey="priority" tickLine={false} axisLine={false} tick={{ fill: "var(--color-muted-foreground)", fontSize: 12 }} />
                    <YAxis allowDecimals={false} tickLine={false} axisLine={false} tick={{ fill: "var(--color-muted-foreground)", fontSize: 12 }} />
                    <Tooltip cursor={{ fill: "var(--color-muted)" }} contentStyle={{ borderRadius: 8, border: "1px solid var(--color-border)", background: "var(--color-popover)" }} />
                    <Bar dataKey="open" name="Open" stackId="a" fill="var(--color-primary)" radius={[0, 0, 4, 4]} isAnimationActive={false} />
                    <Bar dataKey="done" name="Done" stackId="a" fill="var(--color-success)" radius={[4, 4, 0, 0]} isAnimationActive={false} />
                  </BarChart>
                </ResponsiveContainer>
              </div>
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  );
}
