import { cn } from '#lib/utils.js';

/** A row in a SplitView's list; the selected one is marked. */
export function rowClass(selected: boolean) {
	return cn(
		'flex w-full flex-col gap-0.5 border-b border-border/60 py-2.5 pr-5 pl-(--gx) text-left transition-colors hover:bg-muted',
		selected && 'bg-secondary hover:bg-secondary'
	);
}

/** Shows a newly selected item from its top; on a narrow window, where it sits below the list,
 *  it is scrolled into view, so that picking a row visibly does something. */
export function reveal(detail?: HTMLElement | null) {
	if (!detail) return;
	detail.scrollTop = 0;
	if (!matchMedia('(min-width: 1024px)').matches) {
		detail.scrollIntoView({ block: 'start', behavior: 'smooth' });
	}
}
