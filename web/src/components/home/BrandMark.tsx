export function BrandMark({ compact = false }: { compact?: boolean }) {
  return (
    <div className="flex items-center gap-2.5" translate="no">
      <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-[var(--color-surface-3)] ring-1 ring-white/10">
        <svg viewBox="0 0 24 24" className="h-3.5 w-3.5" fill="none" aria-hidden="true">
          <circle cx="12" cy="12" r="3.2" fill="#f5f5f5" />
          <circle cx="12" cy="12" r="8" stroke="#f5f5f5" strokeWidth="1.6" strokeOpacity="0.45" />
        </svg>
      </div>
      {!compact && (
        <span className="text-[14px] font-medium text-[var(--color-text-primary)]">AppKitchen</span>
      )}
    </div>
  );
}
