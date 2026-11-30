import type { ComponentProps } from "react";
import { cn } from "../../lib/cn";

export interface LabelProps extends ComponentProps<"label"> {
  /** Appends a red asterisk. */
  required?: boolean;
}

export function Label({ className, required, children, ...props }: LabelProps) {
  return (
    <label className={cn("inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-sm leading-none font-medium text-foreground", className)} {...props}>
      {children}
      {required && <span aria-hidden className="text-danger">*</span>}
    </label>
  );
}
