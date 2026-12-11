import { cn } from '#lib/utils.js';

/** A row in a SplitView's list; the selected one is marked. */
export function rowClass(selected: boolean) {
	return cn(
		'flex w-full flex-col gap-1 border-b px-4 py-3.5 text-left transition-colors hover:bg-muted/60',
		selected && 'bg-accent shadow-[inset_3px_0_0_var(--primary)] hover:bg-accent'
	);
}
