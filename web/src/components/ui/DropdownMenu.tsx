import type { ComponentPropsWithoutRef, ReactNode } from "react";
import * as DropdownMenuPrimitive from "@radix-ui/react-dropdown-menu";

export const DropdownMenu = DropdownMenuPrimitive.Root;
export const DropdownMenuTrigger = DropdownMenuPrimitive.Trigger;

export function DropdownMenuContent({
  className = "",
  sideOffset = 6,
  align = "end",
  children,
  ...props
}: ComponentPropsWithoutRef<typeof DropdownMenuPrimitive.Content>) {
  return (
    <DropdownMenuPrimitive.Portal>
      <DropdownMenuPrimitive.Content
        align={align}
        sideOffset={sideOffset}
        className={`z-50 min-w-[180px] overflow-hidden rounded-xl border border-[var(--color-border-strong)] bg-[var(--color-surface-2)] p-1 text-xs text-[var(--color-text-primary)] shadow-2xl ${className}`}
        {...props}
      >
        {children}
      </DropdownMenuPrimitive.Content>
    </DropdownMenuPrimitive.Portal>
  );
}

export function DropdownMenuItem({
  className = "",
  destructive = false,
  children,
  ...props
}: ComponentPropsWithoutRef<typeof DropdownMenuPrimitive.Item> & {
  destructive?: boolean;
  children: ReactNode;
}) {
  return (
    <DropdownMenuPrimitive.Item
      className={`flex cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-xs outline-none transition-colors select-none data-[disabled]:pointer-events-none data-[disabled]:opacity-40 ${
        destructive
          ? "text-rose-300 data-[highlighted]:bg-rose-500/15 data-[highlighted]:text-rose-200"
          : "text-[var(--color-text-primary)] data-[highlighted]:bg-[var(--color-surface-3)]"
      } ${className}`}
      {...props}
    >
      {children}
    </DropdownMenuPrimitive.Item>
  );
}

export function DropdownMenuSeparator({ className = "" }: { className?: string }) {
  return (
    <DropdownMenuPrimitive.Separator
      className={`my-1 h-px bg-[var(--color-border-subtle)] ${className}`}
    />
  );
}

export function DropdownMenuLabel({
  className = "",
  children,
}: {
  className?: string;
  children: ReactNode;
}) {
  return (
    <DropdownMenuPrimitive.Label
      className={`px-2.5 py-1 text-[11px] font-medium text-[var(--color-text-muted)] ${className}`}
    >
      {children}
    </DropdownMenuPrimitive.Label>
  );
}
