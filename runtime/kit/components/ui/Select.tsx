import type { ComponentProps } from "react";
import { cn } from "../../lib/cn";
import { fieldClass } from "./field";

export interface SelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

export interface SelectProps extends ComponentProps<"select"> {
  /** Shorthand for <option> children. */
  options?: SelectOption[];
  /** Adds a disabled empty first option. */
  placeholder?: string;
}

/**
 * Native <select> (not a custom popover), so automated `select` ops and keyboard work everywhere.
 * value / defaultValue / onChange / data-testid pass straight through.
 */
export function Select({ className, options, placeholder, children, ...props }: SelectProps) {
  return (
    <div className="relative w-full">
      <select className={cn(fieldClass, "h-9 appearance-none pr-9 pl-3", className)} {...props}>
        {placeholder !== undefined && (
          <option value="" disabled>
            {placeholder}
          </option>
        )}
        {options?.map(o => (
          <option key={o.value} value={o.value} disabled={o.disabled}>
            {o.label}
          </option>
        ))}
        {children}
      </select>
      <svg
        aria-hidden
        viewBox="0 0 16 16"
        className="pointer-events-none absolute top-1/2 right-3 size-4 -translate-y-1/2 text-muted-foreground"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d="m4 6 4 4 4-4" />
      </svg>
    </div>
  );
}
