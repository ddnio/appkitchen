import { useState, type FormEvent } from "react";
import { Check, ClipboardList, Plus, RotateCcw, Trash2 } from "lucide-react";
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  Dialog,
  EmptyState,
  Input,
  Label,
  Select,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  cn,
  useToast,
} from "@/components/ui";
import { db, type DbRecord } from "@/lib/db";

export type Priority = "high" | "medium" | "low";
export type Status = "todo" | "done";
export type Task = DbRecord<{ title: string; priority: Priority; status: Status }>;

const priorityBadge = { high: "danger", medium: "warning", low: "info" } as const;

interface TaskBoardProps {
  tasks: Task[];
  loading: boolean;
  /** Called after any write so the parent reloads from the database. */
  onChange: () => Promise<void>;
}

export function TaskBoard({ tasks, loading, onChange }: TaskBoardProps) {
  const toast = useToast();
  const [title, setTitle] = useState("");
  const [priority, setPriority] = useState<Priority>("medium");
  const [saving, setSaving] = useState(false);
  const [pendingDelete, setPendingDelete] = useState<Task | null>(null);

  async function addTask(event: FormEvent) {
    event.preventDefault();
    const name = title.trim();
    if (!name) return;
    setSaving(true);
    try {
      await db.add("tasks", { title: name, priority, status: "todo" as Status });
      setTitle("");
      await onChange();
      toast.success("Task added", name);
    } catch (error) {
      toast.error("Could not add task", String((error as Error).message));
    } finally {
      setSaving(false);
    }
  }

  async function toggle(task: Task) {
    await db.update<Task>("tasks", task.id, { status: task.status === "done" ? "todo" : "done" });
    await onChange();
  }

  async function confirmDelete() {
    if (!pendingDelete) return;
    await db.remove("tasks", pendingDelete.id);
    setPendingDelete(null);
    await onChange();
    toast("Task deleted");
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Tasks</CardTitle>
        <form onSubmit={addTask} className="mt-3 flex flex-col gap-3 sm:flex-row sm:items-end" data-testid="task-form">
          <div className="flex flex-1 flex-col gap-1.5">
            <Label htmlFor="task-title">Title</Label>
            <Input
              id="task-title"
              data-testid="task-input"
              placeholder="e.g. Draft launch announcement"
              value={title}
              onChange={e => setTitle(e.target.value)}
              autoComplete="off"
            />
          </div>
          <div className="flex flex-col gap-1.5 sm:w-40">
            <Label htmlFor="task-priority">Priority</Label>
            <Select
              id="task-priority"
              data-testid="task-priority"
              value={priority}
              onChange={e => setPriority(e.target.value as Priority)}
              options={[
                { value: "high", label: "High" },
                { value: "medium", label: "Medium" },
                { value: "low", label: "Low" },
              ]}
            />
          </div>
          <Button type="submit" data-testid="add-task" loading={saving} disabled={!title.trim()}>
            <Plus /> Add task
          </Button>
        </form>
      </CardHeader>

      <CardContent>
        {loading ? (
          <div className="flex flex-col gap-2" aria-busy="true">
            {[0, 1, 2].map(i => (
              <div key={i} className="h-10 animate-pulse rounded-lg bg-muted" />
            ))}
          </div>
        ) : tasks.length === 0 ? (
          <EmptyState
            data-testid="empty-state"
            icon={ClipboardList}
            title="No tasks yet"
            description="Add your first task above to start tracking progress."
          />
        ) : (
          <Table data-testid="task-list">
            <TableHeader>
              <TableRow>
                <TableHead className="w-12">Done</TableHead>
                <TableHead>Task</TableHead>
                <TableHead className="w-28">Priority</TableHead>
                <TableHead className="w-28">Status</TableHead>
                <TableHead className="w-12" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {tasks.map(task => {
                const isDone = task.status === "done";
                return (
                  <TableRow key={task.id} data-testid="task-item" data-status={task.status}>
                    <TableCell>
                      <Button
                        variant={isDone ? "secondary" : "outline"}
                        size="sm"
                        className="size-7 px-0"
                        aria-label={isDone ? "Mark as to do" : "Mark as done"}
                        data-testid="task-toggle"
                        onClick={() => toggle(task)}
                      >
                        {isDone ? <RotateCcw /> : <Check />}
                      </Button>
                    </TableCell>
                    <TableCell className={cn("font-medium", isDone && "text-muted-foreground line-through")} data-testid="task-title">
                      {task.title}
                    </TableCell>
                    <TableCell>
                      <Badge variant={priorityBadge[task.priority]}>{task.priority}</Badge>
                    </TableCell>
                    <TableCell>
                      <Badge variant={isDone ? "success" : "outline"} dot data-testid="task-status">
                        {isDone ? "Done" : "To do"}
                      </Badge>
                    </TableCell>
                    <TableCell>
                      <Button variant="ghost" size="sm" className="size-7 px-0 text-muted-foreground hover:text-danger" aria-label="Delete task" data-testid="task-delete" onClick={() => setPendingDelete(task)}>
                        <Trash2 />
                      </Button>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </CardContent>

      <Dialog
        open={pendingDelete !== null}
        onClose={() => setPendingDelete(null)}
        title="Delete task?"
        description={pendingDelete ? `“${pendingDelete.title}” will be removed permanently.` : undefined}
        size="sm"
        data-testid="delete-dialog"
        footer={
          <>
            <Button variant="outline" onClick={() => setPendingDelete(null)} data-testid="delete-cancel">
              Cancel
            </Button>
            <Button variant="danger" onClick={confirmDelete} data-testid="delete-confirm">
              Delete
            </Button>
          </>
        }
      />
    </Card>
  );
}
