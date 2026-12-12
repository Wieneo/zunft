<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import Segmented from '#lib/components/Segmented.svelte';
	import StateIcon from '#lib/components/cases/StateIcon.svelte';
	import type { RunItem } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { runActive, runsQuery } from '#lib/queries.js';
	import { runTitle } from '#lib/runs.js';
	import { shortName } from '#lib/relations.js';
	import { formatDateTime, formatDuration, formatTokens, shortAge } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Every agent run, newest first: what it worked on, where it stands, how long it took and how
	// many tokens it used. Which runs show (those at work, failed, done; one agent; one repository)
	// lives in the address, so Back from a run returns to the same list.
	const runs = createQuery(() => runsQuery());
	const all = $derived(runs.data ?? []);

	const param = (k: string) => page.url.searchParams.get(k);
	function to(changes: Record<string, string | null>) {
		const q = new URLSearchParams(page.url.search);
		for (const [k, v] of Object.entries(changes)) {
			if (v) q.set(k, v);
			else q.delete(k);
		}
		const qs = q.toString();
		void goto(`${resolve('/(app)/guild/runs')}${qs ? `?${qs}` : ''}` as ResolvedPathname, {
			replace: true,
			reset: false
		});
	}

	type Show = 'all' | 'on' | 'failed' | 'done';
	const kinds: Record<Exclude<Show, 'all'>, (r: RunItem) => boolean> = {
		on: (r) => runActive(r.status),
		failed: (r) => r.status === 'failed' || r.status === 'timed_out',
		done: (r) => r.status === 'succeeded'
	};
	const show = $derived<Show>(
		param('show') === 'on' || param('show') === 'failed' || param('show') === 'done'
			? (param('show') as Show)
			: 'all'
	);
	const agent = $derived(param('agent') ?? '');
	const repo = $derived(param('repo') ?? '');
	let search = $state('');

	const roles = $derived([...new Set(all.map((r) => r.role))].sort());
	const repos = $derived([...new Set(all.map((r) => r.repo))].sort((a, b) => a.localeCompare(b)));
	// The runs of the chosen agent and repository that match the search; the tabs count these.
	const scoped = $derived.by(() => {
		const q = search.trim().toLowerCase();
		return all.filter(
			(r) =>
				(!agent || r.role === agent) &&
				(!repo || r.repo === repo) &&
				(!q || [runTitle(r), r.repo, r.task ?? ''].some((v) => v.toLowerCase().includes(q)))
		);
	});
	const items = $derived(show === 'all' ? scoped : scoped.filter(kinds[show]));
	const filtered = $derived(!!agent || !!repo || !!search.trim() || show !== 'all');

	// Where a run stands: the sign and the words.
	function standing(r: RunItem): { state: string; words: string; tone: string } {
		switch (r.status) {
			case 'queued':
				return { state: 'ci', words: 'Waits for a slot', tone: 'text-muted-foreground' };
			case 'running':
				return { state: 'active', words: 'At work', tone: 'font-medium text-primary' };
			case 'succeeded':
				return { state: 'done', words: 'Done', tone: 'text-success' };
			case 'timed_out':
				return { state: 'failed', words: 'Ran out of time', tone: 'text-destructive' };
			case 'cancelled':
				return { state: 'pending', words: 'Stopped', tone: 'text-muted-foreground' };
		}
		return { state: 'failed', words: 'Failed', tone: 'text-destructive' };
	}

	const runHref = (r: RunItem) => resolve('/(app)/guild/runs/[id]', { id: r.id });
	const th =
		'border-b px-2 pt-2.5 pb-1.5 text-left text-[11px] leading-[14px] font-semibold tracking-[0.06em] text-muted-foreground uppercase first:pl-(--gx) last:pr-(--gx)';
	const td =
		'border-b border-border/60 px-2 py-2 align-middle transition-colors first:pl-(--gx) last:pr-(--gx) group-hover:bg-muted';
	const field =
		'h-8 rounded-lg border border-input bg-background px-2.5 text-[13px] outline-none focus-visible:ring-2 focus-visible:ring-ring/50';
</script>

<svelte:head><title>Runs · Zunft</title></svelte:head>

<div class="bleed-x -mt-6 flex flex-wrap items-center gap-x-4 gap-y-2 border-b py-2.5">
	<h1 class="text-xl leading-8 font-bold">Runs</h1>
	<Segmented
		label="Show"
		value={show}
		onchange={(v) => to({ show: v === 'all' ? null : v })}
		items={[
			{ id: 'all', label: 'All', count: scoped.length },
			{ id: 'on', label: 'At work', count: scoped.filter(kinds.on).length },
			{ id: 'failed', label: 'Failed', count: scoped.filter(kinds.failed).length, tone: 'bad' },
			{ id: 'done', label: 'Done', count: scoped.filter(kinds.done).length }
		]}
	/>
	<span class="flex-1"></span>
	<input
		type="search"
		bind:value={search}
		placeholder="Search the runs"
		aria-label="Search the runs"
		class={cn(field, 'w-52 max-w-full')}
	/>
	<select
		value={agent}
		onchange={(e) => to({ agent: e.currentTarget.value })}
		aria-label="Agent"
		class={field}
	>
		<option value="">Every agent</option>
		{#each roles as r (r)}<option value={r}>{agentOf(r).name}</option>{/each}
	</select>
	<select
		value={repo}
		onchange={(e) => to({ repo: e.currentTarget.value })}
		aria-label="Repository"
		class={cn(field, 'max-w-56')}
	>
		<option value="">Every repository</option>
		{#each repos as r (r)}<option value={r}>{r}</option>{/each}
	</select>
</div>

{#if runs.isPending}
	<div class="flex flex-col gap-3 py-5" aria-busy="true" aria-label="Loading the runs">
		{#each { length: 8 }, i (i)}
			<Skeleton class="h-10 w-full rounded-lg" />
		{/each}
	</div>
{:else}
	<div class="-mx-(--gx) overflow-x-auto">
		<table
			class="w-full min-w-[52rem] table-fixed border-separate border-spacing-0 text-[13px] leading-[18px]"
		>
			<thead>
				<tr>
					<th scope="col" class={cn(th, 'w-[5%]')}><span class="sr-only">Agent</span></th>
					<th scope="col" class={cn(th, 'w-[41%]')}>Run</th>
					<th scope="col" class={cn(th, 'w-[18%]')}>Repository</th>
					<th scope="col" class={cn(th, 'w-[14%]')}>Where it stands</th>
					<th scope="col" class={cn(th, 'w-[7%] text-right')}>Started</th>
					<th scope="col" class={cn(th, 'w-[8%] text-right')}>Took</th>
					<th scope="col" class={cn(th, 'w-[7%] text-right')}>Tokens</th>
				</tr>
			</thead>
			<tbody>
				{#each items as r (r.id)}
					{@const st = standing(r)}
					<tr class="group cursor-pointer" onclick={() => goto(runHref(r))}>
						<td class={td}><AgentBadge role={r.role} size="sm" /></td>
						<th scope="row" class={cn(td, 'text-left font-normal')}>
							<a href={runHref(r)} class="block">
								<span class="block truncate text-sm leading-5 font-medium">{runTitle(r)}</span>
								<span class="block truncate text-xs leading-4 text-muted-foreground">
									{agentOf(r.role).name}{r.task ? ` · ${r.task}` : ''}
								</span>
							</a>
						</th>
						<td class={cn(td, 'truncate')} title={r.repo}>{shortName(r.repo)}</td>
						<td class={td}>
							<span class={cn('flex items-center gap-1.5', st.tone)}>
								<StateIcon state={st.state} />{st.words}
							</span>
						</td>
						<td class={cn(td, 'text-right text-muted-foreground tabular-nums')}>
							<time datetime={r.createdAt} title={formatDateTime(r.createdAt)}>
								{shortAge(r.createdAt)}
							</time>
						</td>
						<td class={cn(td, 'text-right whitespace-nowrap tabular-nums')}>
							{r.startedAt ? formatDuration(r.startedAt, r.finishedAt) : '–'}
						</td>
						<td
							class={cn(td, 'text-right tabular-nums')}
							title="{r.tokensUsed.toLocaleString('en')} of {r.tokenBudget.toLocaleString('en')}"
						>
							{formatTokens(r.tokensUsed)}
						</td>
					</tr>
				{:else}
					<tr>
						<td colspan="7" class="px-(--gx) py-10 text-center text-sm text-muted-foreground">
							{filtered
								? 'No run matches.'
								: 'No runs yet. New case gives the guild something to do.'}
						</td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
	{#if all.length >= 100}
		<p class="pt-4 text-xs text-muted-foreground">The latest 100 runs.</p>
	{/if}
{/if}
