# AppKitchen UI kit (`@/components/ui`, `@/lib/*`)

Prebuilt, Tailwind v4 styled React 19 components for generated apps. No network, no CDN.
Import everything from the barrel:

```tsx
import { Button, Card, CardHeader, CardTitle, CardContent, Input, Label, Select, Tabs, TabsList, TabsTrigger, TabsContent,
  Badge, Table, TableHeader, TableBody, TableRow, TableHead, TableCell, Dialog, Stat, EmptyState, Progress,
  ToastProvider, useToast, cn } from "@/components/ui";
import { db, type DbRecord } from "@/lib/db";
import { Plus, Trash2, Users } from "lucide-react";             // icons
import { BarChart, Bar, XAxis, YAxis, ResponsiveContainer } from "recharts"; // charts
```

Path aliases: `@/components/ui` → `kit/components/ui/index.ts`, `@/lib/*` → `kit/lib/*`, `@/*` → the app's `src/*`.

## Rules

- Every component passes unknown props (`data-testid`, `id`, `aria-*`, `onClick`, ...) to its root DOM element.
- `Input`, `Textarea`, `Select` are the **native** elements: use `value` + `onChange` (controlled) or `defaultValue` (uncontrolled). Automated `fill` / `select` triggers React state.
- Never use `alert` / `confirm` / `prompt`: use `Dialog` for confirmations and `useToast` for feedback.
- Style with semantic tokens so light/dark both work: `bg-background`, `bg-card`, `bg-muted`, `text-foreground`, `text-muted-foreground`, `border-border`, `bg-primary text-primary-foreground`, `text-success|warning|danger|info`, `ring-ring`. Opacity modifiers work: `bg-primary/10`.
- Dark mode: toggle the `dark` class on `<html>`; use `dark:` variants for raw palette colors.
- Numbers in stats and tables already use tabular numerals.
- Wrap the root once in `<ToastProvider>` (in `main.tsx`).

## Components

| Component | Props (besides native element props) | Notes |
|---|---|---|
| `Button` | `variant?: "primary" \| "secondary" \| "outline" \| "ghost" \| "danger"` (primary), `size?: "sm" \| "md" \| "lg" \| "icon"` (md), `loading?: boolean` | `type="button"` by default; pass `type="submit"` in forms. Put Lucide icons as children: `<Button><Plus /> Add</Button>`; icons are sized automatically. `buttonClass(variant, size, className)` styles a link as a button. |
| `Card`, `CardHeader`, `CardTitle`, `CardDescription`, `CardContent`, `CardFooter` | — | `CardContent` has no top padding; place it after `CardHeader`. `CardFooter` has a top border. |
| `Input` | native `<input>` | `type="number"` gets tabular numerals. `aria-invalid` turns the border red. |
| `Textarea` | native `<textarea>`, `rows` default 3 | Vertically resizable. |
| `Select` | native `<select>`, `options?: { value, label, disabled? }[]`, `placeholder?: string` | `placeholder` adds a disabled empty option (pair with `value=""` initially). You can also pass `<option>` children. |
| `Label` | native `<label>`, `required?: boolean` | Use `htmlFor` matching the field `id`. |
| `Tabs` | `value?` + `onValueChange?` (controlled) or `defaultValue?` | Arrow / Home / End keys move between tabs. |
| `TabsList` | `variant?: "pill" \| "underline"` (pill = segmented control) | |
| `TabsTrigger` | `value: string` | Gets `role="tab"`, `aria-selected`, `data-state="active"`. Put `data-testid` here. |
| `TabsContent` | `value: string`, `keepMounted?: boolean` | Inactive panels unmount unless `keepMounted`. |
| `Badge` | `variant?: "default" \| "success" \| "warning" \| "danger" \| "info" \| "outline"`, `dot?: boolean` | Small rounded pill for status. |
| `Table`, `TableHeader`, `TableBody`, `TableRow`, `TableHead`, `TableCell` | native table elements | Horizontal scroll wrapper, hover rows, uppercase muted headers. Put `data-testid` on `TableRow` for item checks. |
| `Dialog` | `open: boolean`, `onClose(): void`, `title?`, `description?`, `footer?`, `children?`, `size?: "sm" \| "md" \| "lg"`, `closeOnBackdrop?: boolean` (true), `className?`, `data-testid?` | Portal to `document.body`. Esc, backdrop click and the × button call `onClose`. Focus is trapped and restored. Put action buttons in `footer`. |
| `Stat` | `title`, `value`, `subtitle?`, `trend?: number \| string`, `invertTrend?`, `icon?: ReactNode`, `valueTestId?` | KPI card. Numeric `trend` = percent with ▲/▼ and green/red. `valueTestId` goes on the number element. |
| `EmptyState` | `icon?: LucideIcon` (component, e.g. `icon={Users}`), `title`, `description?`, `action?` | Dashed box for empty lists. |
| `Progress` | `value: number`, `max?` (100), `tone?: "primary" \| "success" \| "warning" \| "danger"`, `size?: "sm" \| "md"` | `role="progressbar"`, animated width. |
| `ToastProvider` / `useToast()` | `toast(titleOrOptions)`, `toast.success(title, description?)`, `toast.error(title, description?)`, `toast.dismiss(id)` | Options: `{ title, description?, tone?: "default" \| "success" \| "error" \| "warning" \| "info", duration?: ms (3500, 0 = sticky) }`. Each toast has `data-testid="toast"`. |
| `cn(...classes)` | strings, arrays, `{ "class": condition }` | Joins truthy class names. |

## `@/lib/db`

Typed wrapper over the injected `window.db` runtime. Records are scoped to the app and persist across reloads.
Every stored record has the string fields `id`, `created_at`, and `updated_at` supplied by the runtime.

```ts
type Task = { title: string; done: boolean; priority: number };

await db.list<Task>("tasks");                                   // DbRecord<Task>[]
await db.get<Task>("tasks", id);                                 // DbRecord<Task> | null
await db.query<Task>("tasks", { where: { done: false }, sort: { priority: "desc", created_at: "asc" }, limit: 10 });
await db.count<Task>("tasks", { done: true });                   // number
const t = await db.add<Task>("tasks", { title: "Ship", done: false, priority: 2 }); // returns stored record
await db.update<Task>("tasks", t.id, { done: true });            // shallow merge, returns updated record
await db.remove("tasks", t.id);
await db.batch([                                                 // one transaction; any failure rolls back all
  { op: "update", collection: "members", id: memberId, data: { sessions: 4 } },
  { op: "add", collection: "visits", data: { member_id: memberId } },
  { op: "remove", collection: "holds", id: holdId },
]);                                                              // [{ op, collection, id, item? }] in input order
```

- In preview and published apps, `get`, `query`, and `count` run on the server. Exported HTML uses local storage.
- `where` matches exact JSON field values. `sort` keys apply in priority order with `"asc" | "desc"`. `limit` is a nonnegative integer.
- Use one collection per entity and link with `<entity>_id` fields (e.g. `customer_id`). Join in JS after `list`/`query`.
- Calls time out after 5 s and reject with an `Error`; wrap writes in `try/catch` and report with `toast.error`.
- After a write, reload from `db` (or update local state from the returned record) so UI and storage agree.

### Conditional batches

```ts
await db.batch([
  { op: "update", collection: "stock", id: productId, if: { quantity: { gte: 3 } }, inc: { quantity: -3 } },
  { op: "add", collection: "orders", ref: "order", data: { status: "paid" } },
  { op: "add", collection: "order_items", data: { order_id: "$order.id", product_id: productId, quantity: 3 } },
]);
```

- Reference names start with an ASCII letter and use up to 32 letters, digits, or underscores. Use the full string `"$order.id"` in a later operation's `id` or a nested value in `data`. Write `"$$order.id"` to store the literal `"$order.id"`.
- An `if` on update or remove can check exact values or use `eq`, `ne`, `gt`, `gte`, `lt`, and `lte`. Ordered comparisons require two numbers or two strings. All predicates must pass. Catch a failed condition using the error's `code === "condition_failed"` and its zero-based `op_index`.
- `inc` applies finite deltas to existing numeric fields. It can be used without `data`, or alongside a patch to different fields. A batch accepts up to 200 operations and 1 MiB of input.

## Tailwind

`kit/styles/base.css` is the stylesheet entry (`@import "tailwindcss"` + `@theme` tokens + base layer).
The sidecar (`runtime/tailwind-sidecar.mjs`) always scans the kit, so its classes are present in every build;
app files only need their own classes. Arbitrary values (`grid-cols-[1fr_2fr]`), variants (`hover:`, `md:`, `dark:`)
and `@apply` in extra CSS all work. Extra animations: `animate-fade-in`, `animate-pop-in`, `animate-slide-up`.
