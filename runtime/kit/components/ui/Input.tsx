import type { ComponentProps } from "react";
import { cn } from "../../lib/cn";
import { fieldClass } from "./field";

/**
 * Thin wrapper over the native <input>. Every native prop (value, defaultValue, onChange,
 * data-testid, name ...) is passed straight through, so automated fill/typing triggers React state.
 */
export function Input({ className, type = "text", ...props }: ComponentProps<"input">) {
  return <input type={type} className={cn(fieldClass, "h-9 px-3", type === "number" && "tabular-nums", className)} {...props} />;
}
