import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { cn } from "../../lib/cn";

export type ToastTone = "default" | "success" | "error" | "warning" | "info";

export interface ToastOptions {
  title: ReactNode;
  description?: ReactNode;
  tone?: ToastTone;
  /** Milliseconds before auto-dismiss; 0 keeps it until closed. Default 3500. */
  duration?: number;
}

interface ToastItem extends ToastOptions {
  id: number;
}

export interface ToastApi {
  (options: ToastOptions | string): number;
  success(title: ReactNode, description?: ReactNode): number;
  error(title: ReactNode, description?: ReactNode): number;
  dismiss(id: number): void;
}

const ToastContext = createContext<ToastApi | null>(null);

const tones: Record<ToastTone, string> = {
  default: "before:bg-muted-foreground",
  success: "before:bg-success",
  error: "before:bg-danger",
  warning: "before:bg-warning",
  info: "before:bg-info",
};

/** Wrap the app once: `<ToastProvider><App /></ToastProvider>`. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const next = useRef(0);

  const dismiss = useCallback((id: number) => setItems(list => list.filter(t => t.id !== id)), []);

  const api = useMemo(() => {
    const show = ((options: ToastOptions | string) => {
      const id = ++next.current;
      const item = typeof options === "string" ? { title: options } : options;
      setItems(list => [...list.slice(-3), { ...item, id }]);
      return id;
    }) as ToastApi;
    show.success = (title, description) => show({ title, description, tone: "success" });
    show.error = (title, description) => show({ title, description, tone: "error" });
    show.dismiss = dismiss;
    return show;
  }, [dismiss]);

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div aria-live="polite" className="pointer-events-none fixed right-4 bottom-4 z-[60] flex w-full max-w-sm flex-col gap-2">
        {items.map(item => (
          <ToastView key={item.id} item={item} onClose={dismiss} />
        ))}
      </div>
    </ToastContext.Provider>
  );
}

function ToastView({ item, onClose }: { item: ToastItem; onClose: (id: number) => void }) {
  const duration = item.duration ?? 3500;
  useEffect(() => {
    if (!duration) return;
    const timer = setTimeout(() => onClose(item.id), duration);
    return () => clearTimeout(timer);
  }, [duration, onClose, item.id]);
  return (
    <div
      role={item.tone === "error" ? "alert" : "status"}
      aria-live={item.tone === "error" ? "assertive" : "polite"}
      data-atoms-toast=""
      data-testid="toast"
      className={cn(
        "pointer-events-auto relative flex animate-slide-up items-start gap-3 overflow-hidden rounded-lg border border-border bg-popover py-3 pr-3 pl-4 text-sm shadow-lg",
        "before:absolute before:inset-y-0 before:left-0 before:w-1",
        tones[item.tone ?? "default"],
      )}
    >
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="font-medium">{item.title}</span>
        {item.description && <span className="text-muted-foreground">{item.description}</span>}
      </div>
      <button
        type="button"
        aria-label="关闭"
        onClick={() => onClose(item.id)}
        className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
      >
        <svg aria-hidden viewBox="0 0 16 16" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round">
          <path d="m4 4 8 8M12 4l-8 8" />
        </svg>
      </button>
    </div>
  );
}

/** `const toast = useToast(); toast.success("Saved")`. Requires <ToastProvider>. */
export function useToast(): ToastApi {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error("useToast must be used inside <ToastProvider>");
  return ctx;
}
