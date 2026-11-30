import type { ComponentProps, ReactNode } from "react";
import { cn } from "../../lib/cn";

export interface StatProps extends Omit<ComponentProps<"div">, "title"> {
  title: ReactNode;
  value: ReactNode;
  /** Small line under the value, e.g. "vs last week". */
  subtitle?: ReactNode;
  /** Percent change; sign picks color and arrow. Pass a string to show it verbatim (neutral). */
  trend?: number | string;
  /** Flip trend colors when a decrease is good (e.g. costs). */
  invertTrend?: boolean;
  /** Usually a Lucide icon element: `icon={<Users />}`. */
  icon?: ReactNode;
  /** data-testid placed on the value element, so checks can read the number directly. */
  valueTestId?: string;
}

export function Stat({ title, value, subtitle, trend, invertTrend, icon, valueTestId, className, ...props }: StatProps) {
  const numeric = typeof trend === "number";
  const good = numeric && (invertTrend ? trend < 0 : trend > 0);
  const bad = numeric && (invertTrend ? trend > 0 : trend < 0);
  return (
    <div className={cn("flex flex-col gap-3 rounded-xl border border-border bg-card p-5 shadow-sm", className)} {...props}>
      <div className="flex items-start justify-between gap-3">
        <span className="text-sm font-medium text-muted-foreground">{title}</span>
        {icon && <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary [&_svg]:size-4">{icon}</span>}
      </div>
      <div className="flex items-baseline gap-2">
        <span data-testid={valueTestId} className="text-2xl leading-none font-semibold tracking-tight tabular-nums">
          {value}
        </span>
        {trend !== undefined && (
          <span
            className={cn(
              "inline-flex items-center rounded-md px-1.5 py-0.5 text-xs font-medium tabular-nums",
              good && "bg-success/12 text-success",
              bad && "bg-danger/10 text-danger",
              !good && !bad && "bg-muted text-muted-foreground",
            )}
          >
            {numeric ? `${trend > 0 ? "▲" : trend < 0 ? "▼" : ""} ${Math.abs(trend)}%`.trim() : trend}
          </span>
        )}
      </div>
      {subtitle && <span className="text-xs text-muted-foreground">{subtitle}</span>}
    </div>
  );
}
