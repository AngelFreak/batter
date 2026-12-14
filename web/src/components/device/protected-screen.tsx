import { EyeOff } from 'lucide-react';
import { cx } from '@/components/ui';
import type { ProtectedScreen } from '@/lib/protected-screen';

/**
 * A small "Protected" chip over a live picture. It never takes clicks, so the
 * picture under it stays usable.
 */
export function ProtectedChip({ note, className }: { note: ProtectedScreen; className?: string }) {
  return (
    <span
      role="status"
      title={note.body}
      className={cx(
        'pointer-events-none inline-flex items-center gap-1.5 border border-vx-warn/50 bg-vx-recessed/90 px-2 py-1',
        'font-mono text-[11px] uppercase leading-none tracking-wide text-vx-warn',
        className,
      )}
    >
      <EyeOff size={12} aria-hidden />
      {note.label}
      <span className="sr-only">: {note.body}</span>
    </span>
  );
}

/**
 * The viewer's explanation over a black protected screen. Clicks pass through
 * to the phone.
 */
export function ProtectedOverlay({ note }: { note: ProtectedScreen }) {
  return (
    <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center p-6">
      <div role="status" className="max-w-sm border border-vx-warn/40 bg-vx-elevated/95 p-5 text-center">
        <p className="mb-2 inline-flex items-center gap-2 font-mono text-[11px] uppercase tracking-wide text-vx-warn">
          <EyeOff size={14} aria-hidden />
          {note.title}
        </p>
        <p className="text-sm text-vx-fg-muted">{note.body}</p>
      </div>
    </div>
  );
}
