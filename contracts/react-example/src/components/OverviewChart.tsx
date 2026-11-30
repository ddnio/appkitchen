import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { STAGES, type Customer } from "../types";

// Derive chart rows from real records; never hardcode mock numbers.
export function OverviewChart({ customers }: { customers: Customer[] }) {
  const data = STAGES.map(s => ({
    stage: s.label,
    value: customers.filter(c => c.stage === s.value).reduce((sum, c) => sum + c.value, 0),
  }));
  const axis = { fill: "var(--color-muted-foreground)", fontSize: 12 };
  return (
    <div className="h-64 w-full" data-testid="overview-chart">
      <ResponsiveContainer width="100%" height="100%" initialDimension={{ width: 600, height: 256 }}>
        <BarChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
          <CartesianGrid vertical={false} stroke="var(--color-border)" />
          <XAxis dataKey="stage" tickLine={false} axisLine={false} tick={axis} />
          <YAxis allowDecimals={false} tickLine={false} axisLine={false} tick={axis} width={56} />
          <Tooltip
            cursor={{ fill: "var(--color-muted)" }}
            formatter={v => [`¥${Number(v).toLocaleString()}`, "金额"]}
            contentStyle={{ borderRadius: 8, border: "1px solid var(--color-border)", background: "var(--color-popover)" }}
          />
          <Bar dataKey="value" fill="var(--color-primary)" radius={[6, 6, 0, 0]} isAnimationActive={false} />
        </BarChart>
      </ResponsiveContainer>
    </div>
  );
}
