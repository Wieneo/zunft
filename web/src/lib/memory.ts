import type { QueryClient } from '@tanstack/svelte-query';
import { toast } from 'svelte-sonner';
import { api, unwrap, type MemoryEntry } from '#lib/api/client.js';

export type SharedScope = 'repo' | 'team' | 'global';

export const sharedScopes: { value: SharedScope; label: string; hint: string }[] = [
	{ value: 'repo', label: 'Repo or service', hint: 'Agents working on that repo or service' },
	{ value: 'team', label: 'Team', hint: 'All agent runs for the team' },
	{ value: 'global', label: 'Global', hint: 'Everyone using this Zunft' }
];

export function scopeLabel(e: Pick<MemoryEntry, 'scope' | 'scopeRef'>): string {
	switch (e.scope) {
		case 'repo':
			return `Repo · ${e.scopeRef}`;
		case 'team':
			return 'Team';
		case 'global':
			return 'Global';
		default:
			return 'Personal';
	}
}

/** Refreshes everything memory-related after a change. */
export function refresh(qc: QueryClient) {
	void qc.invalidateQueries({ queryKey: ['memory'] });
	void qc.invalidateQueries({ queryKey: ['refusals'] });
	void qc.invalidateQueries({ queryKey: ['approvals-summary'] });
}

/** Runs a change, shows a toast, refreshes the lists. Returns whether it worked. */
export async function act(qc: QueryClient, run: () => Promise<unknown>, done: string) {
	try {
		await run();
		toast.success(done);
		refresh(qc);
		return true;
	} catch (e) {
		toast.error(e instanceof Error ? e.message : String(e));
		return false;
	}
}

const path = (id: string) => ({ params: { path: { id } } });

export const memoryApi = {
	propose: (content: string) =>
		unwrap(api.POST('/api/memory', { body: { content, scope: 'personal' } })),
	confirm: (id: string) => unwrap(api.POST('/api/memory/{id}/confirm', path(id))),
	reject: (id: string, note: string) =>
		unwrap(api.POST('/api/memory/{id}/reject', { ...path(id), body: { note } })),
	edit: (id: string, body: { content?: string; scope?: SharedScope; scopeRef?: string }) =>
		unwrap(api.PATCH('/api/memory/{id}', { ...path(id), body })),
	share: (id: string, scope: SharedScope, scopeRef: string) =>
		unwrap(api.POST('/api/memory/{id}/share', { ...path(id), body: { scope, scopeRef } })),
	remove: (id: string) => unwrap(api.DELETE('/api/memory/{id}', path(id)))
};

export const refusalsApi = {
	ack: (id: string) => unwrap(api.POST('/api/memory/refusals/{id}/ack', { ...path(id), body: {} })),
	reject: (id: string, note: string) =>
		unwrap(api.POST('/api/memory/refusals/{id}/reject', { ...path(id), body: { note } }))
};

// Where an entry came from, as links to check it against: e.g. the Jira issue the Indexer read.
export function sourceLinks(entry: MemoryEntry): { href: string; label: string }[] {
	return (entry.sourceLinks ?? [])
		.filter((l) => l.startsWith('https://') || l.startsWith('http://'))
		.map((href) => {
			try {
				const u = new URL(href);
				return { href, label: u.pathname.split('/').filter(Boolean).pop() ?? u.host };
			} catch {
				return { href, label: href };
			}
		});
}
