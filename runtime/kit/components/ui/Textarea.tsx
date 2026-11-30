import type { ComponentProps } from "react";
import { cn } from "../../lib/cn";
import { fieldClass } from "./field";

/** Native <textarea>; all props (value, onChange, data-testid ...) pass through. */
export function Textarea({ className, rows = 3, ...props }: ComponentProps<"textarea">) {
  return <textarea rows={rows} className={cn(fieldClass, "min-h-20 resize-y px-3 py-2", className)} {...props} />;
}
