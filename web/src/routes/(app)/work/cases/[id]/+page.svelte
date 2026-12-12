<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { toast } from 'svelte-sonner';
	import Plus from '@lucide/svelte/icons/plus';
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import StageStrip from '#lib/components/cases/StageStrip.svelte';
	import GateDetail from '#lib/components/cases/GateDetail.svelte';
	import DesignView from '#lib/components/cases/DesignView.svelte';
	import { api, unwrap, type CaseEvent } from '#lib/api/client.js';
	import { caseQuery } from '#lib/queries.js';
	import { caseOrigin, gateLabels, stateLabels } from '#lib/cases.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// A case (D101): its stages, what waits for people right here, its tickets and reviews across
	// repositories, and everything that happened in it.
	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const query = createQuery(() => caseQuery(id));
	const c = $derived(query.data);

	let closing = $state(false);
	let reason = $state('');
	let busy = $state(false);

	async function close(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			await unwrap(
				api.POST('/api/cases/{id}/close', { params: { path: { id } }, body: { reason } })
			);
			void qc.invalidateQueries({ queryKey: ['case', id] });
			void qc.invalidateQueries({ queryKey: ['cases'] });
			closing = false;
			toast.success('Case closed.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	const stateChip: Record<string, string> = {
		you: 'bg-attention-soft text-warning',
		active: 'bg-secondary text-primary',
		failed: 'bg-destructive/10 text-destructive',
		ci: 'bg-background text-muted-foreground',
		pending: 'bg-background text-muted-foreground',
		done: 'bg-background text-success',
		closed: 'bg-background text-muted-foreground'
	};
	const itemState: Record<string, string> = {
		you: 'text-warning font-semibold',
		failed: 'text-destructive',
		active: 'text-primary',
		done: 'text-success'
	};
	const sevClass: Record<string, string> = {
		high: 'bg-destructive/10 text-destructive',
		medium: 'bg-attention-soft text-warning',
		low: 'bg-muted text-muted-foreground'
	};
	const stageLabel: Record<string, string> = {
		audit: 'Audit',
		design: 'Design',
		implement: 'Implement',
		review: 'Review',
		ship: 'Ship',
		post: 'Post',
		done: 'Done'
	};

	// The timeline by day, newest first.
	const days = $derived.by(() => {
		const out: { day: string; events: CaseEvent[] }[] = [];
		const fmt = new Intl.DateTimeFormat('en-GB', {
			weekday: 'long',
			day: 'numeric',
			month: 'long'
		});
		for (const ev of c?.timeline ?? []) {
			const day = fmt.format(new Date(ev.at));
			if (out.at(-1)?.day !== day) out.push({ day, events: [] });
			out.at(-1)!.events.push(ev);
		}
		return out;
	});
	const time = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });
	const findingHref = $derived(
		`${resolve('/(app)/knowledge/findings')}?id=${c?.finding?.id ?? ''}` as ResolvedPathname
	);
</script>

{#if c}
	<PageHeader band title={c.title}>
		{#snippet crumbs()}
			<a href={resolve('/(app)/work')} class="text-primary hover:underline">Work</a> / Case
		{/snippet}
		{#snippet meta()}
			<span class={cn('rounded-full px-3 py-1 font-semibold', stateChip[c.state])}>
				{c.status === 'closed' ? 'Closed' : c.state === 'done' ? 'Done' : c.summary}
			</span>
			<span class="text-muted-foreground">
				{c.repos.join(', ') || 'no repository yet'} · {caseOrigin(c)} · opened {timeAgo(
					c.createdAt
				)}
			</span>
		{/snippet}
		{#snippet actions()}
			{#if c.status !== 'closed' && c.kind !== 'review' && !c.design}
				<Button
					variant="outline"
					onclick={() =>
						openNewTask({
							role: 'architect',
							caseId: c.id,
							caseTitle: c.title,
							repoName: c.repos[0]
						})}
				>
					Ask the Architect
				</Button>
			{/if}
			{#if c.status !== 'closed' && c.kind !== 'review'}
				<Button
					variant="outline"
					onclick={() =>
						openNewTask({
							role: 'engineer',
							caseId: c.id,
							caseTitle: c.title,
							repoName: c.repos[0]
						})}
				>
					<Plus /> Add a ticket
				</Button>
			{/if}
			{#if c.status !== 'closed'}
				<Button variant="ghost" onclick={() => (closing = !closing)}>Close the case</Button>
			{/if}
		{/snippet}
	</PageHeader>

	{#if closing}
		<form onsubmit={close} class="mb-6 flex flex-col gap-2 rounded-2xl border bg-card p-4">
			<Textarea
				bind:value={reason}
				maxlength={1000}
				rows={2}
				aria-label="Why close it?"
				placeholder="Why does nobody work on it any more? e.g. We replace the service next quarter."
			/>
			<div class="flex flex-wrap items-center justify-between gap-2">
				<span class="text-sm text-muted-foreground">
					Nothing is cancelled: runs finish and pushes keep waiting until someone decides them.
				</span>
				<div class="flex gap-2">
					<Button type="button" variant="ghost" onclick={() => (closing = false)}>Cancel</Button>
					<Button type="submit" variant="destructive" disabled={busy}>Close</Button>
				</div>
			</div>
		</form>
	{/if}

	<StageStrip stages={c.stages} variant="full" class="mb-6" />

	<div class="flex flex-wrap items-start gap-6">
		<div class="flex min-w-0 flex-[999_1_640px] flex-col gap-6">
			{#if c.design}
				<!-- The Architect's design (D103): decided here when it waits, kept here afterwards. -->
				<section
					aria-label="The design"
					class={cn(
						'overflow-hidden rounded-2xl border bg-card',
						c.design.status === 'proposed' && 'border-attention'
					)}
				>
					<DesignView design={c.design} />
				</section>
			{/if}

			{#if c.gates.filter((g) => g.kind !== 'design').length}
				<section aria-labelledby="gates" class="flex flex-col gap-3">
					<h2 id="gates" class="font-display text-xl font-bold">
						Waits for you <span class="text-muted-foreground">
							{c.gates.filter((g) => g.kind !== 'design').length}
						</span>
					</h2>
					{#each c.gates.filter((g) => g.kind !== 'design') as g (g.id)}
						<article class="overflow-hidden rounded-2xl border border-attention bg-card">
							<p class="flex items-center gap-2 bg-attention-soft px-4 py-2 text-sm">
								<AgentBadge role={g.role} size="sm" />
								<span class="font-semibold text-warning">{gateLabels[g.kind]}</span>
								<span class="text-muted-foreground">· {g.repo} · {timeAgo(g.createdAt)}</span>
							</p>
							<div class="max-h-[75vh] overflow-y-auto">
								<GateDetail gate={g} caseId={c.id} finding={c.finding ?? null} />
							</div>
						</article>
					{/each}
				</section>
			{/if}

			{#if c.tickets.length}
				<section aria-labelledby="tickets" class="flex flex-col gap-3">
					<h2 id="tickets" class="font-display text-xl font-bold">
						Tickets <span class="text-muted-foreground">{c.tickets.length}</span>
					</h2>
					<div class="overflow-hidden rounded-2xl border">
						{#each c.tickets as t (t.id)}
							<div
								class="flex flex-wrap items-center gap-x-5 gap-y-1 border-b px-4 py-3 last:border-b-0"
							>
								<a
									href={resolve('/(app)/work/tasks/[id]', { id: t.id })}
									class="flex min-w-0 flex-[1_1_18rem] flex-col hover:underline"
								>
									<span class="font-semibold">{t.title}</span>
									<span class="text-sm text-muted-foreground">
										{[t.repo.name, ...(t.changeSet?.repos ?? []).map((p) => p.repo)].join(' + ')} · from
										<span class="font-mono">{t.base}</span>
									</span>
								</a>
								<span class="w-24 text-sm text-muted-foreground">
									{stageLabel[t.stage] ?? t.stage}
								</span>
								<span class={cn('flex-[0_1_16rem] text-sm', itemState[t.state])}>{t.status}</span>
								{#if t.pullRequest}
									<a
										href={t.pullRequest.url}
										target="_blank"
										rel="external noopener noreferrer"
										class="flex items-center gap-1 text-sm text-primary hover:underline"
									>
										#{t.pullRequest.number}
										{t.pullRequest.state}
										<ExternalLink class="size-3.5" />
									</a>
								{/if}
							</div>
						{/each}
					</div>
				</section>
			{/if}

			{#if c.reviews.length}
				<section aria-labelledby="reviews" class="flex flex-col gap-3">
					<h2 id="reviews" class="font-display text-xl font-bold">
						Reviews <span class="text-muted-foreground">{c.reviews.length}</span>
					</h2>
					<div class="overflow-hidden rounded-2xl border">
						{#each c.reviews as r (r.id)}
							<div
								class="flex flex-wrap items-center gap-x-5 gap-y-1 border-b px-4 py-3 last:border-b-0"
							>
								<a
									href={resolve('/(app)/work/reviews/[id]', { id: r.id })}
									class="flex min-w-0 flex-[1_1_18rem] flex-col hover:underline"
								>
									<span class="font-semibold">{r.title}</span>
									<span class="text-sm text-muted-foreground">
										{r.repo.name} · <span class="font-mono">{r.base}…{r.head}</span>
									</span>
								</a>
								<span class="w-24 text-sm text-muted-foreground">
									{stageLabel[r.stage] ?? r.stage}
								</span>
								<span class={cn('flex-[0_1_16rem] text-sm', itemState[r.state])}>{r.status}</span>
								{#if r.pullRequest}
									<a
										href={r.pullRequest.url}
										target="_blank"
										rel="external noopener noreferrer"
										class="flex items-center gap-1 text-sm text-primary hover:underline"
									>
										#{r.pullRequest.number}
										<ExternalLink class="size-3.5" />
									</a>
								{/if}
							</div>
						{/each}
					</div>
				</section>
			{/if}

			<section aria-labelledby="timeline" class="flex flex-col gap-3">
				<h2 id="timeline" class="font-display text-xl font-bold">What happened</h2>
				{#each days as d (d.day)}
					<div class="flex flex-col gap-1">
						<h3 class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
							{d.day}
						</h3>
						<ol class="flex flex-col">
							{#each d.events as ev, i (ev.at + i)}
								<li class="flex gap-3 border-l-2 py-2 pl-4" style="margin-left: 11px">
									<span class="-ml-[29px] shrink-0 rounded-full bg-background p-0.5">
										{#if ev.role === 'person' || ev.role === 'github' || ev.role === 'zunft'}
											<span
												class="grid size-6 place-items-center rounded-full bg-foreground text-[10px] font-bold text-background"
											>
												{ev.role === 'github'
													? 'GH'
													: ev.role === 'zunft'
														? 'Z'
														: ev.who.slice(0, 1)}
											</span>
										{:else}
											<AgentBadge role={ev.role} size="sm" />
										{/if}
									</span>
									<span class="flex min-w-0 flex-1 flex-col gap-0.5 text-sm">
										<span>
											<span class="font-semibold">{ev.who}</span>
											{ev.text}
										</span>
										{#if ev.detail || ev.runId}
											<span class="text-muted-foreground">
												{ev.detail}
												{#if ev.runId}
													· <a
														href={resolve('/(app)/guild/runs/[id]', { id: ev.runId })}
														class="text-primary hover:underline"
													>
														the run
													</a>
												{/if}
											</span>
										{/if}
									</span>
									<span class="shrink-0 text-xs text-muted-foreground tabular-nums">
										{time.format(new Date(ev.at))}
									</span>
								</li>
							{/each}
						</ol>
					</div>
				{/each}
			</section>
		</div>

		<aside class="flex min-w-0 flex-[1_1_300px] flex-col gap-4 lg:sticky lg:top-24">
			{#if c.finding}
				{@const f = c.finding}
				<section
					aria-label="The finding"
					class="flex flex-col gap-2 rounded-2xl border bg-card p-5"
				>
					<span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
						The finding
					</span>
					<span class="flex items-start gap-2">
						<AgentBadge role="auditor" size="sm" />
						<span class="font-semibold">{f.title}</span>
					</span>
					<span class="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
						<span class={cn('rounded-full px-2 py-0.5 text-xs font-bold', sevClass[f.severity])}>
							{f.severity}
						</span>
						{f.repo} · {f.domain} · {f.status}
					</span>
					<p class="line-clamp-4 text-sm leading-relaxed">{f.explanation}</p>
					<a href={findingHref} class="text-sm font-semibold text-primary hover:underline">
						The whole finding →
					</a>
				</section>
			{/if}
			<section
				aria-label="About the case"
				class="flex flex-col gap-3 rounded-2xl bg-muted p-5 text-sm"
			>
				<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
					<dt class="text-muted-foreground">Status</dt>
					<dd>
						{c.status === 'closed'
							? 'closed'
							: c.status === 'done'
								? 'done'
								: (stateLabels[c.state] ?? c.state)}
					</dd>
					<dt class="text-muted-foreground">Opened</dt>
					<dd>{formatDateTime(c.createdAt)}{c.createdBy ? ` by ${c.createdBy}` : ''}</dd>
					{#if c.endedAt}
						<dt class="text-muted-foreground">{c.status === 'closed' ? 'Closed' : 'Done'}</dt>
						<dd>{formatDateTime(c.endedAt)}{c.closedBy ? ` by ${c.closedBy}` : ''}</dd>
					{/if}
					<dt class="text-muted-foreground">Repositories</dt>
					<dd>{c.repos.join(', ') || '–'}</dd>
				</dl>
				{#if c.closeReason}
					<p class="rounded-lg bg-card px-3 py-2 italic">{c.closeReason}</p>
				{/if}
			</section>
		</aside>
	</div>
{:else if query.isError}
	<p class="text-destructive">{query.error.message}</p>
{:else}
	<p class="text-muted-foreground">Loading…</p>
{/if}
