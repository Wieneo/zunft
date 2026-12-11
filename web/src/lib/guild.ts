import type { RunItem } from '#lib/api/client.js';
import { agents, type Agent } from '#lib/agents.js';
import { runActive } from '#lib/queries.js';

export type AgentState = Agent & {
	/** Its runs that are running (longest first), then those queued (in order). */
	active: RunItem[];
	running: number;
	queued: number;
	/** Its newest run that ended. */
	last?: RunItem;
};

/** Each agent with its runs: an agent's state is its runs, not the tasks waiting for a person. */
export function agentStates(runs: RunItem[]): AgentState[] {
	return agents.map((a) => {
		const mine = runs.filter((r) => r.role === a.role);
		const active = mine
			.filter((r) => runActive(r.status))
			.sort(
				(a, b) =>
					Number(a.status === 'queued') - Number(b.status === 'queued') ||
					(a.startedAt ?? a.createdAt).localeCompare(b.startedAt ?? b.createdAt)
			);
		return {
			...a,
			active,
			running: active.filter((r) => r.status === 'running').length,
			queued: active.filter((r) => r.status === 'queued').length,
			last: mine.find((r) => !runActive(r.status))
		};
	});
}
