<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { buttonVariants } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { reposQuery, reviewRequestsQuery, runsQuery, workItemsQuery } from '#lib/queries.js';
	import {
		groupLabels,
		reviewState,
		taskState,
		toneClass,
		toneDot,
		type Group
	} from '#lib/work.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Work: the Engineer's tasks and QA's reviews in one list, grouped by where they stand.
	const tickets = createQuery(() => workItemsQuery());
	const requests = createQuery(() => reviewRequestsQuery());
	const repos = createQuery(() => reposQuery());
	const runs = createQuery(() => runsQuery());

	type Row = {
		id: string;
		href: ResolvedPathname;
		role: 'engineer' | 'qa';
		title: string;
		source: string;
		at: string;
		state: ReturnType<typeof taskState>;
	};
	const rows = $derived.by(() => {
		const out: Row[] = [];
		for (const w of tickets.data ?? []) {
			out.push({
				id: w.id,
				href: resolve('/(app)/work/tasks/[id]', { id: w.id }),
				role: 'engineer',
				title: w.title,
				source: `${w.repo.name} · from ${w.base}`,
				at: w.createdAt,
				state: taskState(w)
			});
		}
		for (const r of requests.data ?? []) {
			out.push({
				id: r.id,
				href: resolve('/(app)/work/reviews/[id]', { id: r.id }),
				role: 'qa',
				title: r.title,
				source: `${r.repo.name} · ${r.base} → ${r.head}`,
				at: r.createdAt,
				state: reviewState(r)
			});
		}
		return out.sort((a, b) => b.at.localeCompare(a.at));
	});
	const groups: Group[] = ['you', 'progress', 'queued', 'failed', 'done'];
	let showAll = $state<Partial<Record<Group, boolean>>>({});
	const inGroup = (g: Group) => rows.filter((r) => r.state.group === g);

	const weekAgo = Date.now() - 7 * 86_400_000;
	const week = $derived.by(() => {
		const recent = (runs.data ?? []).filter((r) => new Date(r.createdAt).getTime() > weekAgo);
		return {
			done: rows.filter((r) => r.state.group === 'done' && new Date(r.at).getTime() > weekAgo)
				.length,
			runs: recent.length,
			failed: recent.filter((r) => ['failed', 'timed_out'].includes(r.status)).length
		};
	});
	const loading = $derived(tickets.isPending || requests.isPending);
</script>

<PageHeader
	title="Work"
	description="The Engineer's tasks and QA's reviews, and where each one stands."
/>

{#if repos.data && repos.data.length === 0}
	<div class="flex flex-col items-center gap-3 rounded-2xl border border-dashed p-8 text-center">
		<p class="text-muted-foreground">Add a repository before giving the guild a task.</p>
		<a
			href={resolve('/(app)/settings/sources')}
			class={buttonVariants({ variant: 'outline', size: 'sm' })}
		>
			Add a repository
		</a>
	</div>
{:else}
	<div class="flex flex-wrap items-start gap-7">
		<div class="flex min-w-0 flex-[999_1_600px] flex-col gap-6">
			{#if loading}
				<p class="text-muted-foreground">Loading…</p>
			{:else if rows.length === 0}
				<div class="rounded-2xl border border-dashed p-8 text-center text-muted-foreground">
					No tasks yet. Give the Engineer something to change, or ask QA for a review.
				</div>
			{/if}
			{#each groups as g (g)}
				{@const items = inGroup(g)}
				{#if items.length}
					<section class="flex flex-col gap-2" aria-labelledby="group-{g}">
						<h2
							id="group-{g}"
							class="flex items-center gap-2 font-sans text-sm font-semibold tracking-normal text-muted-foreground"
						>
							{groupLabels[g]} · {items.length}
						</h2>
						{#each (g === 'done' || g === 'failed') && !showAll[g] ? items.slice(0, 5) : items as r (r.id)}
							<a
								href={r.href}
								class={cn(
									'flex flex-wrap items-center gap-x-5 gap-y-2 rounded-2xl border px-4 py-3.5 transition-colors hover:border-primary/40 hover:bg-muted/40',
									g === 'you' && 'bg-attention-soft/60'
								)}
							>
								<span class="flex min-w-0 flex-[1_1_320px] items-center gap-3">
									<AgentBadge role={r.role} />
									<span class="min-w-0">
										<span class="block leading-snug font-semibold">{r.title}</span>
										<span class="block truncate text-[13px] text-muted-foreground">{r.source}</span>
									</span>
								</span>
								<span
									class={cn(
										'flex w-52 items-center gap-2 text-[13px] font-semibold',
										toneClass[r.state.tone]
									)}
								>
									<span class={cn('size-2 shrink-0 rounded-full', toneDot[r.state.tone])}></span>
									{r.state.label}
								</span>
								<span class="w-24 text-right text-[13px] text-muted-foreground">
									{timeAgo(r.at)}
								</span>
							</a>
						{/each}
						{#if (g === 'done' || g === 'failed') && items.length > 5 && !showAll[g]}
							<button
								type="button"
								class="self-start text-sm font-medium text-primary hover:underline"
								onclick={() => (showAll[g] = true)}
							>
								Show all {items.length}
							</button>
						{/if}
					</section>
				{/if}
			{/each}
		</div>

		<aside class="flex min-w-0 flex-[1_1_300px] flex-col gap-5">
			<section class="rounded-[1.25rem] bg-muted p-5" aria-labelledby="week">
				<h2 id="week" class="mb-3.5 text-xl font-bold">The last 7 days</h2>
				<div class="grid grid-cols-3 gap-2.5">
					<div>
						<div class="font-display text-3xl font-bold">{week.done}</div>
						<div class="text-[13px] text-muted-foreground">tasks done</div>
					</div>
					<div>
						<div class="font-display text-3xl font-bold">{week.runs}</div>
						<div class="text-[13px] text-muted-foreground">agent runs</div>
					</div>
					<div>
						<div class={cn('font-display text-3xl font-bold', week.failed && 'text-destructive')}>
							{week.failed}
						</div>
						<div class="text-[13px] text-muted-foreground">runs failed</div>
					</div>
				</div>
			</section>
			<section class="flex flex-col gap-2.5 rounded-[1.25rem] border p-5" aria-labelledby="start">
				<h2 id="start" class="text-xl font-bold">Start something</h2>
				<button
					type="button"
					onclick={() => openNewTask({ role: 'engineer' })}
					class="flex items-center gap-3 rounded-xl p-2 text-left hover:bg-muted"
				>
					<AgentBadge role="engineer" size="sm" />
					<span class="text-sm"><span class="font-semibold">Engineer</span> · change code</span>
				</button>
				<button
					type="button"
					onclick={() => openNewTask({ role: 'qa' })}
					class="flex items-center gap-3 rounded-xl p-2 text-left hover:bg-muted"
				>
					<AgentBadge role="qa" size="sm" />
					<span class="text-sm"><span class="font-semibold">QA</span> · review a branch</span>
				</button>
			</section>
		</aside>
	</div>
{/if}
