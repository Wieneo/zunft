<script lang="ts">
	import { resolve } from '$app/paths';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import StateIcon from '#lib/components/cases/StateIcon.svelte';
	import type { Run } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { runStanding } from '#lib/runs.js';
	import { formatDateTime, formatDuration, shortAge } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The runs on one task, one review or one stage of a case, newest first: which agent, how it
	// ended, how long it took. Each line opens its run, where the transcript is; an earlier try is
	// as near as the latest one, and a run that still waits or works is as near as a finished one.
	let { runs }: { runs: (Run & { what?: string })[] } = $props();

	// What a run was for, where the agent's name doesn't say it: as the case says it for a run of
	// one of its stages, else from what the run is tied to.
	const what = (r: Run & { what?: string }) =>
		r.what ||
		(r.changeSetId
			? 'reviewed the change'
			: r.partId
				? 'reviewed a part'
				: r.continuesRunId
					? 'went on after a decision'
					: r.findingCheckId
						? 'checked the finding again'
						: '');
</script>

<ul class="flex flex-col border-t border-border/60">
	{#each runs as r (r.id)}
		{@const st = runStanding(r)}
		<li class="border-b border-border/60">
			<a
				href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
				class="-mx-2 grid grid-cols-[1.5rem_minmax(0,1fr)_auto] items-center gap-x-3 rounded-md px-2 py-1.5 text-[13px] leading-5 transition-colors hover:bg-muted sm:grid-cols-[1.5rem_minmax(0,1fr)_auto_8.5rem]"
			>
				<AgentBadge role={r.role} size="sm" />
				<span class="min-w-0 truncate">
					<span class="font-medium">{agentOf(r.role).name}</span>
					{#if what(r)}<span class="text-muted-foreground">{what(r)}</span>{/if}
					{#if r.error && st.state === 'failed'}
						<span class="text-muted-foreground">· {r.error}</span>
					{/if}
				</span>
				<span class={cn('flex items-center gap-1.5 whitespace-nowrap', st.tone)}>
					<StateIcon state={st.state} />{st.words}
				</span>
				<span
					class="hidden text-right whitespace-nowrap text-muted-foreground tabular-nums sm:block"
				>
					{r.startedAt ? formatDuration(r.startedAt, r.finishedAt) : '–'} ·
					<time datetime={r.createdAt} title={formatDateTime(r.createdAt)}>
						{shortAge(r.createdAt)}
					</time>
				</span>
			</a>
		</li>
	{/each}
</ul>
