import type { Consult } from '#lib/api/client.js';

/** How a consult's status reads, and its badge's colour. */
export const consultStatus: Record<Consult['status'], { label: string; class: string }> = {
	blocked: { label: 'Blocked by the checks', class: 'border-destructive text-destructive' },
	waiting: { label: 'Waits for an engineer', class: 'border-primary text-primary' },
	approved: { label: 'Approved, waits for the answer', class: 'border-warning text-warning' },
	answered: { label: 'Answered', class: '' },
	rejected: { label: 'Rejected', class: 'text-muted-foreground' },
	withdrawn: { label: 'Withdrawn', class: 'text-muted-foreground' }
};

/** Who drafted a consult: the agent, and the engineer it drafted for, e.g. "opencode for Lena". */
export function draftedBy(c: Consult): string {
	const agent = c.source || 'an agent';
	return c.draftedBy ? `${agent} for ${c.draftedBy}` : agent;
}
