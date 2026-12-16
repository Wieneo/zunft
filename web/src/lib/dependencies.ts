import type { QueryClient } from '@tanstack/svelte-query';
import { toast } from 'svelte-sonner';
import { api, unwrap, type DependencyRequest } from '#lib/api/client.js';

// Dependency requests (D99): an agent asked Zunft to run a command that installs dependencies.
// It waits here when the command is new for the repository or the files differ from the base.

function refresh(qc: QueryClient) {
	for (const key of [
		'dependency-requests',
		'approvals-summary',
		'work-items',
		'work-item',
		'run'
	]) {
		void qc.invalidateQueries({ queryKey: [key] });
	}
}

/** Approves or rejects a request; true if it went through. */
export async function decideDependencies(
	qc: QueryClient,
	d: DependencyRequest,
	approve: boolean,
	reason: string
): Promise<boolean> {
	const path = { params: { path: { id: d.id } }, body: { reason } };
	try {
		if (approve) {
			await unwrap(api.POST('/api/dependency-requests/{id}/approve', path));
			toast.success('Approved. Zunft runs the command with internet now.');
		} else {
			await unwrap(api.POST('/api/dependency-requests/{id}/reject', path));
			toast.success('Rejected. The agent goes on without it.');
		}
		refresh(qc);
		return true;
	} catch (err) {
		toast.error(err instanceof Error ? err.message : String(err));
		return false;
	}
}

/** A unified diff of one file, with the headers the diff view names it by. */
export function fileDiff(path: string, change: string, diff: string): string {
	const from = change === 'new' ? '/dev/null' : `a/${path}`;
	return `--- ${from}\n+++ b/${path}\n${diff}`;
}

/** Why a request waits for a person. */
export function whyWaiting(d: DependencyRequest): string {
	const changed = d.changes.some((c) => c.change !== 'unchanged');
	if (changed && !d.commandApproved)
		return 'The command is new for this repository, and the files differ from the base commit.';
	if (changed) return 'The files differ from the base commit.';
	return 'The command is new for this repository.';
}

/** What approving a request does to another one that waits in the same repository (D120). */
export function settledText(other: DependencyRequest['settles'][number]): string {
	return other.outcome === 'approved'
		? 'goes through with it: the same command, with files that then need no one.'
		: "isn't run: this command covers its files, and the agent is told to ask with it.";
}
