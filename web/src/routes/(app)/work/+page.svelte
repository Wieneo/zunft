<script lang="ts">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { createQuery } from '@tanstack/svelte-query';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import Inbox from '@lucide/svelte/icons/inbox';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import AtWork from '#lib/components/cases/AtWork.svelte';
	import StageStrip from '#lib/components/cases/StageStrip.svelte';
	import GateDetail from '#lib/components/cases/GateDetail.svelte';
	import ConsultDetail from '#lib/components/ConsultDetail.svelte';
	import FindingDetail from '#lib/components/FindingDetail.svelte';
	import type { Case, CaseGate, Consult, Finding } from '#lib/api/client.js';
	import {
		casesQuery,
		consultsQuery,
		newFindingsQuery,
		pendingJudgementsQuery
	} from '#lib/queries.js';
	import { byUrgency, caseOrigin, columns, gateLabels } from '#lib/cases.js';
	import { draftedBy } from '#lib/consults.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Work (D101): every case from its trigger to done, in one place. What waits for people first,
	// inside the case it belongs to; new findings nobody took on; the pipeline by stage; and what
	// ended this week.
	type Tab = 'needs' | 'findings' | 'pipeline' | 'done';
	function show(t: Tab) {
		chosen = t;
		void goto(`${resolve('/(app)/work')}?tab=${t}` as ResolvedPathname, { replaceState: true });
	}

	const cases = createQuery(() => casesQuery());
	const findings = createQuery(() => newFindingsQuery());
	const judgements = createQuery(() => pendingJudgementsQuery());
	const consults = createQuery(() => consultsQuery());

	const all = $derived(cases.data ?? []);
	const open = $derived(all.filter((c) => c.status === 'open'));
	const needs = $derived(open.filter((c) => c.gates.length).sort(byUrgency));
	const looseConsults = $derived(
		(consults.data ?? []).filter((c) => c.status === 'waiting' || c.status === 'approved')
	);
	const decisions = $derived(needs.reduce((n, c) => n + c.gates.length, 0) + looseConsults.length);
	// Without a tab in the address, Work opens on what waits for you, or on the pipeline when
	// nothing does.
	const tabParam = page.url.searchParams.get('tab');
	let chosen = $state<Tab | null>(
		tabParam === 'needs' ||
			tabParam === 'findings' ||
			tabParam === 'pipeline' ||
			tabParam === 'done'
			? tabParam
			: null
	);
	const tab = $derived<Tab>(chosen ?? (cases.isPending || decisions ? 'needs' : 'pipeline'));
	// Findings no case covers yet: new ones without a task, and those the Compactor thinks are
	// handled elsewhere.
	const triage = $derived.by(() => {
		const out: Finding[] = (findings.data ?? []).filter((f) => !f.task);
		for (const j of judgements.data ?? []) {
			if (!out.some((f) => f.id === j.finding.id)) out.push(j.finding);
		}
		const rank = { high: 0, medium: 1, low: 2 } as Record<string, number>;
		return out.sort(
			(a, b) => rank[a.severity] - rank[b.severity] || b.firstSeen.localeCompare(a.firstSeen)
		);
	});
	const ended = $derived(
		all
			.filter((c) => c.status !== 'open')
			.sort((a, b) => (b.endedAt ?? b.updatedAt).localeCompare(a.endedAt ?? a.updatedAt))
	);

	// The decision on the right: a case's gate, or a consult that belongs to no case.
	type Pick = { kind: 'gate'; c: Case; gate: CaseGate } | { kind: 'consult'; consult: Consult };
	let picked = $state<string | null>(page.url.searchParams.get('item'));
	const flat = $derived<Pick[]>([
		...needs.flatMap((c) => c.gates.map((gate) => ({ kind: 'gate' as const, c, gate }))),
		...looseConsults.map((consult) => ({ kind: 'consult' as const, consult }))
	]);
	const pickId = (p: Pick) => (p.kind === 'gate' ? p.gate.id : p.consult.id);
	const current = $derived(flat.find((p) => pickId(p) === picked) ?? flat[0] ?? null);

	let pickedFinding = $state<string | null>(page.url.searchParams.get('finding'));
	const finding = $derived(triage.find((f) => f.id === pickedFinding) ?? triage[0] ?? null);
	const sameRepo = $derived(
		finding ? open.filter((c) => c.repos.includes(finding.repo)).slice(0, 5) : []
	);

	// j/k or the arrow keys move through the decisions or the findings.
	function onkeydown(e: KeyboardEvent) {
		const t = e.target as HTMLElement;
		if (e.metaKey || e.ctrlKey || e.altKey) return;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		const step = ['j', 'ArrowDown'].includes(e.key) ? 1 : ['k', 'ArrowUp'].includes(e.key) ? -1 : 0;
		if (!step) return;
		if (tab === 'needs' && current) {
			const ids = flat.map(pickId);
			const next = ids[ids.indexOf(pickId(current)) + step];
			if (next) {
				e.preventDefault();
				picked = next;
			}
		} else if (tab === 'findings' && finding) {
			const ids = triage.map((f) => f.id);
			const next = ids[ids.indexOf(finding.id) + step];
			if (next) {
				e.preventDefault();
				pickedFinding = next;
			}
		}
	}

	const board = $derived.by(() => {
		const twoDays = Date.now() - 2 * 86_400_000;
		return columns.map((col) => ({
			...col,
			cases:
				col.id === 'done'
					? ended.filter((c) => new Date(c.endedAt ?? c.updatedAt).getTime() > twoDays)
					: col.id === 'findings'
						? []
						: open.filter((c) => c.column === col.id).sort(byUrgency),
			findings: col.id === 'findings' ? triage : []
		}));
	});

	const tabs = $derived<{ id: Tab; label: string; count: number; attention?: boolean }[]>([
		{ id: 'needs', label: 'Needs you', count: decisions, attention: true },
		{ id: 'findings', label: 'New findings', count: triage.length },
		{ id: 'pipeline', label: 'Pipeline', count: open.length },
		{ id: 'done', label: 'Done this week', count: ended.length }
	]);

	const caseHref = (c: Case) => resolve('/(app)/work/cases/[id]', { id: c.id });
	const sevClass = (s: string) =>
		s === 'high'
			? 'bg-destructive/10 text-destructive'
			: s === 'medium'
				? 'bg-attention-soft text-warning'
				: 'bg-muted text-muted-foreground';
</script>

<svelte:window {onkeydown} />

<PageHeader
	title="Work"
	description="Every case from its trigger to done. What waits for you comes first, inside the case it belongs to."
></PageHeader>

<div class="-mt-2 flex flex-col gap-4">
	<AtWork />

	<div role="tablist" aria-label="Show" class="flex flex-wrap gap-1.5">
		{#each tabs as t (t.id)}
			<button
				type="button"
				role="tab"
				aria-selected={tab === t.id}
				onclick={() => show(t.id)}
				class={cn(
					'flex h-10 items-center gap-2 rounded-full border px-4 text-sm font-semibold transition-colors',
					tab === t.id
						? 'border-foreground bg-foreground text-background'
						: 'bg-background hover:bg-muted'
				)}
			>
				{t.label}
				<span
					class={cn(
						'rounded-full px-1.5 text-xs tabular-nums',
						t.attention && t.count
							? 'bg-attention text-attention-foreground'
							: tab === t.id
								? 'bg-background text-foreground'
								: 'bg-muted text-muted-foreground'
					)}
				>
					{t.count}
				</span>
			</button>
		{/each}
	</div>

	{#if cases.isPending}
		<p class="text-muted-foreground">Loading…</p>
	{:else if tab === 'needs'}
		{#if flat.length === 0}
			<Empty.Root class="rounded-2xl border border-dashed">
				<Empty.Header>
					<Empty.Media variant="icon"><Inbox /></Empty.Media>
					<Empty.Title>Nothing waits for you</Empty.Title>
					<Empty.Description>
						Pushes, reviews to post, the Engineer's questions and dependencies wait here, inside the
						case they belong to, until someone decides.
					</Empty.Description>
				</Empty.Header>
			</Empty.Root>
		{:else}
			<div
				class="grid gap-5 lg:grid-cols-[minmax(20rem,26rem)_minmax(0,1fr)] xl:grid-cols-[minmax(20rem,26rem)_minmax(0,1fr)_minmax(16rem,22rem)]"
			>
				<nav
					aria-label="Decisions by case"
					class="flex min-w-0 flex-col gap-3 lg:max-h-[calc(100dvh-16rem)] lg:overflow-y-auto"
				>
					{#each needs as c (c.id)}
						<article class="shrink-0 overflow-hidden rounded-2xl border bg-card">
							<a
								href={caseHref(c)}
								class="flex flex-col gap-1 bg-muted/50 px-4 pt-3 pb-2.5 hover:bg-muted"
							>
								<span class="flex items-center justify-between gap-3">
									<span class="font-semibold">{c.title}</span>
									<StageStrip stages={c.stages} variant="bar" class="shrink-0" />
								</span>
								<span class="text-xs text-muted-foreground">
									{c.repos.join(', ')} · {caseOrigin(c)}
								</span>
							</a>
							{#each c.gates as g (g.id)}
								<button
									type="button"
									onclick={() => (picked = g.id)}
									aria-pressed={current?.kind === 'gate' && current.gate.id === g.id}
									class={cn(
										'flex w-full items-center gap-3 border-t px-4 py-2.5 text-left transition-colors',
										current?.kind === 'gate' && current.gate.id === g.id
											? 'bg-accent shadow-[inset_3px_0_0_var(--primary)]'
											: 'hover:bg-muted'
									)}
								>
									<AgentBadge role={g.role} size="sm" />
									<span class="flex min-w-0 flex-1 flex-col gap-0.5">
										<span class="flex gap-2 text-xs">
											<span class="shrink-0 font-semibold text-warning">{gateLabels[g.kind]}</span>
											<span class="truncate text-muted-foreground">{g.repo}</span>
										</span>
										<span class="truncate text-sm">{g.title}</span>
									</span>
									<span class="shrink-0 text-xs text-muted-foreground">{timeAgo(g.createdAt)}</span>
								</button>
							{/each}
						</article>
					{/each}
					{#if looseConsults.length}
						<article class="shrink-0 overflow-hidden rounded-2xl border bg-card">
							<div class="flex flex-col gap-1 bg-muted/50 px-4 pt-3 pb-2.5">
								<span class="font-semibold">Questions for an external model</span>
								<span class="text-xs text-muted-foreground">
									From agents on engineers' laptops; in no case
								</span>
							</div>
							{#each looseConsults as q (q.id)}
								<button
									type="button"
									onclick={() => (picked = q.id)}
									aria-pressed={current?.kind === 'consult' && current.consult.id === q.id}
									class={cn(
										'flex w-full items-center gap-3 border-t px-4 py-2.5 text-left transition-colors',
										current?.kind === 'consult' && current.consult.id === q.id
											? 'bg-accent shadow-[inset_3px_0_0_var(--primary)]'
											: 'hover:bg-muted'
									)}
								>
									<span
										class="grid size-6 shrink-0 place-items-center rounded-md bg-foreground text-background"
									>
										<MessageSquare class="size-3.5" />
									</span>
									<span class="flex min-w-0 flex-1 flex-col gap-0.5">
										<span class="text-xs font-semibold text-warning">Consult · {draftedBy(q)}</span>
										<span class="truncate text-sm">{q.question}</span>
									</span>
									<span class="shrink-0 text-xs text-muted-foreground">{timeAgo(q.createdAt)}</span>
								</button>
							{/each}
						</article>
					{/if}
				</nav>

				<section
					aria-label="The selected decision"
					class="min-w-0 overflow-hidden rounded-2xl border bg-card lg:max-h-[calc(100dvh-16rem)] lg:overflow-y-auto"
				>
					{#if current?.kind === 'gate'}
						{#key current.gate.id}
							<GateDetail
								gate={current.gate}
								caseId={current.c.id}
								finding={current.c.finding ?? null}
							/>
						{/key}
					{:else if current?.kind === 'consult'}
						{#key current.consult.id}
							<ConsultDetail item={current.consult} />
						{/key}
					{/if}
				</section>

				{#if current?.kind === 'gate'}
					{@const c = current.c}
					<aside
						aria-label="This case"
						class="hidden min-w-0 flex-col gap-4 self-start rounded-2xl bg-muted p-5 xl:flex"
					>
						<div class="flex flex-col gap-0.5">
							<span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
								This case
							</span>
							<a
								href={caseHref(c)}
								class="font-display text-lg leading-snug font-bold hover:underline"
							>
								{c.title}
							</a>
							<span class="text-xs text-muted-foreground">
								{c.repos.join(', ')} · {caseOrigin(c)}
							</span>
						</div>
						<StageStrip stages={c.stages} variant="chips" />
						<div class="flex flex-col gap-2">
							<span class="text-sm font-semibold">In this case</span>
							{#each c.tickets as t (t.id)}
								<a
									href={resolve('/(app)/work/tasks/[id]', { id: t.id })}
									class="flex flex-col rounded-lg bg-card px-3 py-2 text-sm hover:ring-1 hover:ring-primary/40"
								>
									<span class="truncate font-medium">{t.title}</span>
									<span
										class={cn(
											'text-xs',
											t.state === 'you' ? 'text-warning' : 'text-muted-foreground'
										)}
									>
										{t.repo.name} · {t.status}
									</span>
								</a>
							{/each}
							{#each c.reviews as r (r.id)}
								<a
									href={resolve('/(app)/work/reviews/[id]', { id: r.id })}
									class="flex flex-col rounded-lg bg-card px-3 py-2 text-sm hover:ring-1 hover:ring-primary/40"
								>
									<span class="truncate font-medium">{r.title}</span>
									<span
										class={cn(
											'text-xs',
											r.state === 'you' ? 'text-warning' : 'text-muted-foreground'
										)}
									>
										{r.repo.name} · {r.status}
									</span>
								</a>
							{/each}
						</div>
						<a href={caseHref(c)} class="text-sm font-semibold text-primary hover:underline">
							The whole case →
						</a>
					</aside>
				{/if}
			</div>
		{/if}
	{:else if tab === 'findings'}
		{#if triage.length === 0}
			<Empty.Root class="rounded-2xl border border-dashed">
				<Empty.Header>
					<Empty.Title>No new findings</Empty.Title>
					<Empty.Description>
						Risks the Auditor finds wait here until someone opens a case for them or dismisses them.
						<a href={resolve('/(app)/knowledge/findings')} class="text-primary hover:underline">
							All findings →
						</a>
					</Empty.Description>
				</Empty.Header>
			</Empty.Root>
		{:else}
			<div
				class="grid gap-5 lg:grid-cols-[minmax(20rem,26rem)_minmax(0,1fr)] xl:grid-cols-[minmax(20rem,26rem)_minmax(0,1fr)_minmax(16rem,22rem)]"
			>
				<nav
					aria-label="New findings"
					class="flex min-w-0 flex-col gap-2 lg:max-h-[calc(100dvh-16rem)] lg:overflow-y-auto"
				>
					<p class="text-sm text-muted-foreground">
						Risks no case covers yet. Open a case for one, or dismiss it with a reason the next
						audit reads.
					</p>
					<div class="shrink-0 overflow-hidden rounded-2xl border bg-card">
						{#each triage as f (f.id)}
							<button
								type="button"
								onclick={() => (pickedFinding = f.id)}
								aria-pressed={finding?.id === f.id}
								class={cn(
									'flex w-full items-center gap-3 border-b px-4 py-3 text-left transition-colors last:border-b-0',
									finding?.id === f.id
										? 'bg-accent shadow-[inset_3px_0_0_var(--primary)]'
										: 'hover:bg-muted'
								)}
							>
								<AgentBadge
									role={f.judgement?.status === 'pending' ? 'compactor' : 'auditor'}
									size="sm"
								/>
								<span class="flex min-w-0 flex-1 flex-col gap-0.5">
									<span class="text-sm font-semibold">{f.title}</span>
									<span class="truncate text-xs text-muted-foreground">
										{f.repo} · {f.domain}{f.judgement?.status === 'pending'
											? ' · handled elsewhere?'
											: ''} · {timeAgo(f.firstSeen)}
									</span>
								</span>
								<span
									class={cn(
										'shrink-0 rounded-full px-2 py-0.5 text-xs font-bold',
										sevClass(f.severity)
									)}
								>
									{f.severity}
								</span>
							</button>
						{/each}
					</div>
					<a
						href={resolve('/(app)/knowledge/findings')}
						class="text-sm text-primary hover:underline"
					>
						All findings, also those decided →
					</a>
				</nav>
				<section
					aria-label="The selected finding"
					class="min-w-0 overflow-hidden rounded-2xl border bg-card lg:max-h-[calc(100dvh-16rem)] lg:overflow-y-auto"
				>
					{#if finding}
						{#key finding.id}
							<FindingDetail {finding} />
						{/key}
					{/if}
				</section>
				{#if finding}
					<aside
						aria-label="Around this finding"
						class="hidden min-w-0 flex-col gap-4 self-start rounded-2xl bg-muted p-5 xl:flex"
					>
						<div class="flex flex-col gap-0.5">
							<span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
								Around this finding
							</span>
							<span class="font-display text-lg font-bold">{finding.repo}</span>
						</div>
						<div class="flex flex-col gap-2">
							<span class="text-sm font-semibold">Open cases in {finding.repo}</span>
							{#each sameRepo as c (c.id)}
								<a
									href={caseHref(c)}
									class="flex flex-col rounded-lg bg-card px-3 py-2 text-sm hover:ring-1 hover:ring-primary/40"
								>
									<span class="truncate font-medium">{c.title}</span>
									<span class="text-xs text-muted-foreground">{c.summary}</span>
								</a>
							{:else}
								<span class="text-sm text-muted-foreground">None.</span>
							{/each}
						</div>
					</aside>
				{/if}
			</div>
		{/if}
	{:else if tab === 'pipeline'}
		<p class="text-sm text-muted-foreground">
			Every open case in the column of its earliest unfinished stage; a case that moved on in some
			repositories says so on its card. New findings wait in the first column until someone opens a
			case or dismisses them.
		</p>
		<div class="overflow-x-auto pb-2">
			<div class="grid min-w-[1500px] grid-cols-7 gap-3.5">
				{#each board as col (col.id)}
					<section
						aria-label={col.label}
						class="flex min-h-[28rem] flex-col gap-2.5 rounded-2xl bg-muted p-3"
					>
						<div class="flex items-center gap-2 px-1 pb-1">
							<span
								class="size-2.5 rounded-full"
								style="background: {col.role === 'done'
									? 'var(--color-emerald-700, #15803d)'
									: col.role === 'github'
										? 'var(--foreground)'
										: `var(--agent-${col.role})`}"
								aria-hidden="true"
							></span>
							<h2 class="text-sm font-bold">{col.label}</h2>
							<span class="text-xs text-muted-foreground">{col.who}</span>
							<span class="flex-1"></span>
							<span class="rounded-full bg-card px-1.5 text-xs font-bold text-muted-foreground">
								{col.cases.length + col.findings.length}
							</span>
						</div>
						{#each col.findings as f (f.id)}
							<button
								type="button"
								onclick={() => {
									pickedFinding = f.id;
									show('findings');
								}}
								class="flex flex-col gap-1 rounded-xl border bg-card px-3.5 py-3 text-left hover:border-primary/40"
							>
								<span class="text-sm leading-snug font-semibold">{f.title}</span>
								<span class="flex items-center gap-2 text-xs text-muted-foreground">
									{f.repo}
									<span class={cn('rounded-full px-1.5 font-bold', sevClass(f.severity))}>
										{f.severity}
									</span>
								</span>
							</button>
						{/each}
						{#each col.cases as c (c.id)}
							<a
								href={caseHref(c)}
								class={cn(
									'flex flex-col gap-1.5 rounded-xl border bg-card px-3.5 py-3 hover:border-primary/40',
									c.gates.length && 'border-attention'
								)}
							>
								<span class="text-sm leading-snug font-semibold">{c.title}</span>
								<span class="truncate text-xs text-muted-foreground">
									{c.repos.join(', ')} · {caseOrigin(c)}
								</span>
								<span
									class={cn(
										'self-start rounded-full px-2 py-0.5 text-xs font-semibold',
										c.gates.length
											? 'bg-attention-soft text-warning'
											: c.state === 'active'
												? 'bg-secondary text-primary'
												: c.state === 'failed'
													? 'bg-destructive/10 text-destructive'
													: 'bg-muted text-muted-foreground'
									)}
								>
									{c.summary}
								</span>
								{#if c.tickets.length > 1 && c.tickets.some((t) => t.stage !== c.column)}
									<span class="border-t border-dashed pt-1.5 text-xs text-muted-foreground">
										{c.tickets.filter((t) => t.stage === 'done').length} of {c.tickets.length} tickets
										done
									</span>
								{/if}
							</a>
						{/each}
					</section>
				{/each}
			</div>
		</div>
	{:else}
		<section aria-label="Cases that ended this week" class="overflow-hidden rounded-2xl border">
			{#each ended as c (c.id)}
				<a
					href={caseHref(c)}
					class="flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-4 py-3.5 last:border-b-0 hover:bg-muted"
				>
					<span class="flex min-w-0 flex-[1_1_18rem] flex-col gap-0.5">
						<span class="font-semibold">{c.title}</span>
						<span class="text-sm text-muted-foreground">
							{c.repos.join(', ')} · {caseOrigin(c)}
						</span>
					</span>
					<StageStrip stages={c.stages} variant="bar" />
					<span class="flex-[0_1_16rem] text-right text-sm text-muted-foreground">
						{c.summary} · {timeAgo(c.endedAt ?? c.updatedAt)}
					</span>
				</a>
			{:else}
				<p class="p-4 text-sm text-muted-foreground">Nothing ended this week yet.</p>
			{/each}
		</section>
	{/if}
</div>
