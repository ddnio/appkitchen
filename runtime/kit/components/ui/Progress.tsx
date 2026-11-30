import type { ComponentProps } from "react";
import { cn } from "../../lib/cn";

export interface ProgressProps extends Omit<ComponentProps<"div">, "children"> {
  /** Current value, clamped to 0..max. */
  value: number;
  max?: number;
  tone?: "primary" | "success" | "warning" | "danger";
  size?: "sm" | "md";
}

const tones = { primary: "bg-primary", success: "bg-success", warning: "bg-warning", danger: "bg-danger" };

export function Progress({ value, max = 100, tone = "primary", size = "md", className, ...props }: ProgressProps) {
  const pct = max > 0 ? Math.min(100, Math.max(0, (value / max) * 100)) : 0;
  return (
    <div
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={max}
      aria-valuenow={Math.round(value)}
      className={cn("w-full overflow-hidden rounded-full bg-muted", size === "sm" ? "h-1.5" : "h-2.5", className)}
      {...props}
    >
      <div className={cn("h-full rounded-full transition-[width] duration-500 ease-out", tones[tone])} style={{ width: `${pct}%` }} />
    </div>
  );
}
