<script lang="ts">
	import { tick } from 'svelte';
	import { page } from '$app/state';
	import { afterNavigate, goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { createQuery } from '@tanstack/svelte-query';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Inbox from '@lucide/svelte/icons/inbox';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import LiveBand from '#lib/components/cases/LiveBand.svelte';
	import CaseHead from '#lib/components/cases/CaseHead.svelte';
	import StageRail from '#lib/components/cases/StageRail.svelte';
	import StageStrip from '#lib/components/cases/StageStrip.svelte';
	import GateDetail from '#lib/components/cases/GateDetail.svelte';
	import StuckDetail from '#lib/components/cases/StuckDetail.svelte';
	import StageMark from '#lib/components/cases/StageMark.svelte';
	import ConsultDetail from '#lib/components/ConsultDetail.svelte';
	import LooseDependency from '#lib/components/LooseDependency.svelte';
	import FindingDetail from '#lib/components/FindingDetail.svelte';
	import ConfirmQueue from '#lib/components/ConfirmQueue.svelte';
	import Segmented from '#lib/components/Segmented.svelte';
	import CappedList from '#lib/components/CappedList.svelte';
	import type { Case, CaseGate, Consult, DependencyRequest, Finding } from '#lib/api/client.js';
	import {
		casesQuery,
		consultsQuery,
		dependencyRequestsQuery,
		engineerQuestionsQuery,
		newFindingsQuery,
		pendingJudgementsQuery
	} from '#lib/queries.js';
	import {
		blocksAgent,
		caseOrigin,
		columns,
		gateFacts,
		gateLabels,
		stageColor,
		type GateFacts
	} from '#lib/cases.js';
	import { draftedBy } from '#lib/consults.js';
	import { shortName } from '#lib/relations.js';
	import { navCounts } from '#lib/counts.svelte.js';
	import { formatDateTime, shortAge } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Work (D101, D106): every case from its trigger to done, and everything that waits for a
	// person, in one window that never scrolls as a whole. The agents at work on a band, then what
	// waits for people as a queue with the selected case beside it; cases that are stuck, new
	// findings nobody took on, knowledge to confirm, the pipeline by stage, and what ended this
	// week. The tab and the selection live in the address, so Back returns to them.
	type Tab = 'needs' | 'stuck' | 'findings' | 'confirm' | 'pipeline' | 'done';
	const isTab = (t: string | null): t is Tab =>
		t === 'needs' ||
		t === 'stuck' ||
		t === 'findings' ||
		t === 'confirm' ||
		t === 'pipeline' ||
		t === 'done';
	const param = (k: string) => page.url.searchParams.get(k);

	// Changes the address in place: the page doesn't jump to its top, and the keyboard's focus
	// stays where it is.
	function to(changes: Record<string, string | null>) {
		const q = new URLSearchParams(page.url.search);
		for (const [k, v] of Object.entries(changes)) {
			if (v === null) q.delete(k);
			else q.set(k, v);
		}
		const qs = q.toString();
		void goto(`${resolve('/(app)/work')}${qs ? `?${qs}` : ''}` as ResolvedPathname, {
			replace: true,
			reset: false
		});
	}

	const cases = createQuery(() => casesQuery());
	const counts = navCounts();
	const findings = createQuery(() => newFindingsQuery());
	const judgements = createQuery(() => pendingJudgementsQuery());
	const consults = createQuery(() => consultsQuery());
	const dependencies = createQuery(() => dependencyRequestsQuery());

	const all = $derived(cases.data ?? []);
	const open = $derived(all.filter((c) => c.status === 'open'));

	// What waits for a person: a case's gate, a consult, or a dependency request no open case
	// lists. First what an agent can't go on without, longest wait first; then finished work that
	// waits to leave, the gravest finding first; then what belongs to no case.
	type GatePick = { kind: 'gate'; c: Case; gate: CaseGate; facts: GateFacts };
	type ConsultPick = { kind: 'consult'; consult: Consult };
	type DependencyPick = { kind: 'dependencies'; request: DependencyRequest };
	type Pick = GatePick | ConsultPick | DependencyPick;
	const pickId = (p: Pick) =>
		p.kind === 'gate' ? p.gate.id : p.kind === 'consult' ? p.consult.id : p.request.id;

	const gates = $derived<GatePick[]>(
		open.flatMap((c) =>
			c.gates.map((gate) => ({ kind: 'gate' as const, c, gate, facts: gateFacts(c, gate) }))
		)
	);
	const rank = { high: 0, medium: 1, low: 2 } as const;
	const byWait = (a: GatePick, b: GatePick) => a.gate.createdAt.localeCompare(b.gate.createdAt);
	const blocking = $derived(gates.filter((p) => blocksAgent(p.gate)).sort(byWait));
	const ready = $derived(
		gates
			.filter((p) => !blocksAgent(p.gate))
			.sort(
				(a, b) =>
					rank[a.facts.severity ?? 'medium'] - rank[b.facts.severity ?? 'medium'] || byWait(a, b)
			)
	);
	// Consults belong to no case. One that waits for an approval or for its answer is anyone's;
	// a draft the checks blocked is its author's to rework or withdraw (D106).
	const looseConsults = $derived(
		(consults.data ?? []).filter(
			(c) => c.status === 'waiting' || c.status === 'approved' || (c.status === 'blocked' && c.mine)
		)
	);
	const consultAsk: Record<string, string> = {
		waiting: 'Approve a consult',
		approved: 'Send it and enter the answer',
		blocked: 'Rework your draft: the checks blocked it'
	};
	// Dependency requests that no open case lists (D125): the server says for each one that waits
	// whether a case does, so each is in one place here. Their runs belong to no case (the
	// Indexer's, an audit), or their case ended; no agent waits for the decision.
	const looseDependencies = $derived((dependencies.data ?? []).filter((d) => !d.caseId));
	const flat = $derived<Pick[]>([
		...blocking,
		...ready,
		...looseConsults.map((consult) => ({ kind: 'consult' as const, consult })),
		...looseDependencies.map((request) => ({ kind: 'dependencies' as const, request }))
	]);

	// Open cases nothing moves in any more: a run failed and nobody decided what next.
	const stuck = $derived(
		open
			.filter((c) => !c.gates.length && c.state === 'failed')
			.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
	);
	// Findings no case covers yet: new ones without a task, and those the Compactor thinks are
	// handled elsewhere.
	const triage = $derived.by(() => {
		const out: Finding[] = (findings.data ?? []).filter((f) => !f.task);
		for (const j of judgements.data ?? []) {
			if (!out.some((f) => f.id === j.finding.id)) out.push(j.finding);
		}
		return out.sort(
			(a, b) => rank[a.severity] - rank[b.severity] || b.firstSeen.localeCompare(a.firstSeen)
		);
	});
	const ended = $derived(
		all
			.filter((c) => c.status !== 'open')
			.sort((a, b) => (b.endedAt ?? b.updatedAt).localeCompare(a.endedAt ?? a.updatedAt))
	);

	// Without a tab in the address, Work opens on what waits for you, or on the pipeline when
	// nothing does.
	const tab = $derived<Tab>(
		isTab(param('tab'))
			? (param('tab') as Tab)
			: cases.isPending || flat.length
				? 'needs'
				: 'pipeline'
	);
	const tabs = $derived<{ id: Tab; label: string; count: number; tone?: 'attention' | 'bad' }[]>([
		{ id: 'needs', label: 'Needs you', count: flat.length, tone: 'attention' },
		{ id: 'stuck', label: 'Stuck', count: stuck.length, tone: 'bad' },
		{ id: 'findings', label: 'New findings', count: triage.length },
		{ id: 'confirm', label: 'To confirm', count: counts.review },
		{ id: 'pipeline', label: 'Pipeline', count: open.length },
		{ id: 'done', label: 'Done this week', count: ended.length }
	]);

	// The selected decision and finding. They change at once, and the address follows, so holding
	// a key down moves as fast as the key repeats; Back and Forward bring their selection along.
	let picked = $state(param('item'));
	let pickedFinding = $state(param('finding'));
	let pickedStuck = $state(param('stuck'));
	afterNavigate(({ type }) => {
		if (type !== 'popstate') return;
		picked = param('item');
		pickedFinding = param('finding');
		pickedStuck = param('stuck');
	});
	function select(id: string) {
		picked = id;
		to({ item: id });
	}
	function selectFinding(id: string) {
		pickedFinding = id;
		to({ finding: id });
	}
	function selectStuck(c: Case) {
		// A narrow window has no room for the case beside the list: its page opens instead.
		if (!wide()) {
			void goto(caseHref(c));
			return;
		}
		pickedStuck = c.id;
		to({ stuck: c.id });
	}

	// When the selected decision leaves the queue (decided here, or by someone else), the one that
	// takes its place is selected, not the first.
	let lastIndex = $state(0);
	const current = $derived(
		flat.find((p) => pickId(p) === picked) ?? flat[Math.min(lastIndex, flat.length - 1)] ?? null
	);
	const currentId = $derived(current ? pickId(current) : null);
	$effect(() => {
		const i = flat.findIndex((p) => pickId(p) === picked);
		if (i >= 0) lastIndex = i;
		else if (picked && current) select(pickId(current));
	});

	const finding = $derived(triage.find((f) => f.id === pickedFinding) ?? triage[0] ?? null);
	const stuckCase = $derived(stuck.find((c) => c.id === pickedStuck) ?? stuck[0] ?? null);

	// The question an Engineer asked, for its line in the queue.
	const questions = createQuery(() => ({
		...engineerQuestionsQuery(),
		enabled: blocking.some((p) => p.gate.kind === 'question')
	}));
	function needsText(p: GatePick): string {
		switch (p.gate.kind) {
			case 'design': {
				const options = p.c.design?.versions.at(-1)?.options.length ?? 0;
				return options ? `${options} ${options === 1 ? 'option' : 'options'} to choose from` : '';
			}
			case 'question':
				return (questions.data ?? []).find((q) => q.changeSetId === p.gate.id)?.question ?? '';
			case 'holds':
				return 'The Auditor still sees the finding';
		}
		return '';
	}

	const caseHref = (c: Case) => resolve('/(app)/work/cases/[id]', { id: c.id });
	const wide = () => matchMedia('(min-width: 1024px)').matches;
	function choose(p: Pick) {
		// A narrow window has no room for the decision beside the queue: its case opens instead,
		// or the page of what belongs to no case.
		if (wide()) select(pickId(p));
		else if (p.kind === 'gate') void goto(caseHref(p.c));
		else if (p.kind === 'consult') void goto(resolve('/(app)/knowledge/consults'));
		else void goto(resolve('/(app)/work/dependencies/[id]', { id: p.request.id }));
	}
	function chooseFinding(f: Finding) {
		if (wide()) selectFinding(f.id);
		else void goto(`${resolve('/(app)/knowledge/findings')}?id=${f.id}` as ResolvedPathname);
	}

	// The selection stays in view in its list, and what it opens starts at its top.
	let listEl = $state<HTMLElement | null>(null);
	let detailEl = $state<HTMLElement | null>(null);
	$effect(() => {
		const id =
			tab === 'needs'
				? currentId
				: tab === 'findings'
					? (finding?.id ?? null)
					: tab === 'stuck'
						? (stuckCase?.id ?? null)
						: null;
		if (!id) return;
		void tick().then(() => {
			listEl
				?.querySelector(`[data-item="${CSS.escape(id)}"]`)
				?.scrollIntoView({ block: 'nearest' });
			if (detailEl) detailEl.scrollTop = 0;
		});
	});

	// j/k or the arrow keys move through the queue or the findings; o opens the case.
	function onkeydown(e: KeyboardEvent) {
		if (e.metaKey || e.ctrlKey || e.altKey) return;
		const t = e.target as HTMLElement;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		const step = ['j', 'ArrowDown'].includes(e.key) ? 1 : ['k', 'ArrowUp'].includes(e.key) ? -1 : 0;
		if (tab === 'needs' && current) {
			const next = step ? flat[flat.indexOf(current) + step] : null;
			if (next) {
				e.preventDefault();
				select(pickId(next));
			} else if (e.key === 'o' && current.kind === 'gate') {
				void goto(caseHref(current.c));
			}
		} else if (tab === 'findings' && finding && step) {
			const next = triage[triage.indexOf(finding) + step];
			if (next) {
				e.preventDefault();
				selectFinding(next.id);
			}
		} else if (tab === 'stuck' && stuckCase) {
			const next = step ? stuck[stuck.indexOf(stuckCase) + step] : null;
			if (next) {
				e.preventDefault();
				selectStuck(next);
			} else if (e.key === 'o') {
				void goto(caseHref(stuckCase));
			}
		}
	}

	// The pipeline: every open case in the lane of its earliest unfinished stage. A long lane
	// shows its first cases and how many more (each lane's CappedList owns that state).
	const shown = 6;
	const board = $derived.by(() => {
		const urgency = (c: Case) => (c.gates.length ? 0 : c.state === 'failed' ? 1 : 2);
		return columns.map((col) => ({
			...col,
			cases: open
				.filter((c) => c.column === col.id)
				.sort((a, b) => urgency(a) - urgency(b) || b.updatedAt.localeCompare(a.updatedAt))
		}));
	});
	// What a case's card says about where it stands, in a few words.
	const standing = (c: Case) =>
		c.gates.length
			? gateLabels[c.gates[0].kind] + (c.gates.length > 1 ? ` and ${c.gates.length - 1} more` : '')
			: c.summary;
	const stateDot: Record<string, string> = {
		you: 'bg-attention',
		active: 'bg-primary live-dot text-primary',
		failed: 'bg-destructive',
		ci: 'bg-muted-foreground/50'
	};

	const sevText = {
		high: 'text-destructive',
		medium: 'text-warning',
		low: 'text-muted-foreground'
	} as const;
	const sevDot = {
		high: 'bg-destructive',
		medium: 'bg-attention/60',
		low: 'bg-muted-foreground/40'
	} as const;
	const verdicts = {
		approve: { label: 'Approved', tone: 'text-success' },
		comment: { label: 'Comments', tone: '' },
		request_changes: { label: 'Asks for changes', tone: 'text-warning' }
	} as const;
	const stateTone: Record<string, string> = {
		you: 'text-warning',
		active: 'text-primary',
		failed: 'text-destructive',
		done: 'text-success'
	};

	const th =
		'border-b px-2 pt-2.5 pb-1.5 text-left text-[11px] leading-[14px] font-semibold tracking-[0.06em] text-muted-foreground uppercase first:pl-(--gx) last:pr-5 last:text-right';
	const td =
		'border-b border-border/60 px-2 py-2 align-middle transition-colors first:pl-(--gx) last:pr-5 last:text-right group-hover:bg-muted group-data-[sel=true]:bg-secondary';
	const groupTitle =
		'sticky top-0 z-10 flex items-center gap-2.5 border-b bg-muted px-(--gx) py-2 text-[15px] leading-6 font-bold';
	const groupCount =
		'rounded-full bg-background px-2 font-sans text-xs leading-5 font-semibold tracking-normal tabular-nums';
	const groupNote =
		'ml-auto truncate pr-1 pl-4 font-sans text-xs leading-5 font-normal tracking-normal text-muted-foreground';
</script>

<svelte:head><title>Work · Zunft</title></svelte:head>
<svelte:window {onkeydown} />

{#snippet severity(s: 'low' | 'medium' | 'high' | null)}
	{#if s}
		<span class={cn('inline-flex items-center gap-1.5 font-semibold capitalize', sevText[s])}>
			<span class={cn('size-2 rounded-full', sevDot[s])} aria-hidden="true"></span>{s}
		</span>
	{:else}
		<span class="text-muted-foreground" aria-label="no finding">–</span>
	{/if}
{/snippet}

{#snippet age(iso: string)}
	<time datetime={iso} title={formatDateTime(iso)} class="text-muted-foreground tabular-nums">
		{shortAge(iso)}
	</time>
{/snippet}

<div class="fill-window">
	<h1 class="sr-only">Work</h1>
	<LiveBand />

	<div
		class="flex min-h-13 shrink-0 flex-wrap items-center gap-x-6 gap-y-2 border-b px-(--gx) py-2"
	>
		<Segmented label="Show" value={tab} onchange={(t) => to({ tab: t })} items={tabs} />
		<span class="flex-1"></span>
		{#if tab === 'needs' || tab === 'stuck' || tab === 'findings' || tab === 'confirm'}
			<div class="flex items-center gap-4 text-xs text-muted-foreground max-lg:hidden">
				<span class="flex items-center gap-1.5">
					<kbd class="kbd">J</kbd><kbd class="kbd">K</kbd>move
				</span>
				{#if tab === 'needs'}
					<span class="flex items-center gap-1.5"><kbd class="kbd">A</kbd>ack</span>
					<span class="flex items-center gap-1.5"><kbd class="kbd">R</kbd>reject</span>
					<span class="flex items-center gap-1.5"><kbd class="kbd">O</kbd>open the case</span>
				{/if}
			</div>
		{/if}
	</div>

	{#if cases.isPending}
		<div class="flex flex-col gap-3 px-(--gx) py-5" aria-busy="true" aria-label="Loading the cases">
			{#each { length: 6 }, i (i)}
				<Skeleton class="h-11 w-full max-w-3xl rounded-lg" />
			{/each}
		</div>
	{:else if tab === 'needs'}
		{#if flat.length === 0}
			<div class="grid flex-1 place-items-center p-8">
				<Empty.Root>
					<Empty.Header>
						<Empty.Media variant="icon"><Inbox /></Empty.Media>
						<Empty.Title>Nothing waits for you</Empty.Title>
						<Empty.Description>
							Designs, pushes, reviews to post, the Engineer's questions and dependencies wait here
							until someone decides.
						</Empty.Description>
					</Empty.Header>
				</Empty.Root>
			</div>
		{:else}
			<div
				class="grid min-h-0 flex-1 lg:grid-cols-[minmax(0,45rem)_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]"
			>
				<nav
					bind:this={listEl}
					aria-label="Decisions"
					class="min-h-0 min-w-0 overflow-y-auto pb-6 lg:border-r"
				>
					{#if blocking.length}
						<h2 class={groupTitle}>
							An agent waits on you
							<span class={groupCount}>{blocking.length}</span>
							<span class={groupNote}>A run is paused until someone decides</span>
						</h2>
						<CappedList
							items={blocking}
							selectedIndex={blocking.findIndex((p) => pickId(p) === currentId)}
							buttonClass="py-2 pr-5 pl-(--gx)"
						>
							{#snippet rows(visible)}
								<div class="overflow-x-auto">
									<table
										class="w-full min-w-[35rem] table-fixed border-separate border-spacing-0 text-[13px] leading-[18px]"
									>
										<thead>
											<tr>
												<th scope="col" class={cn(th, 'w-[9%]')}>
													<span class="sr-only">Agent</span>
												</th>
												<th scope="col" class={cn(th, 'w-[42%]')}>Decision</th>
												<th scope="col" class={cn(th, 'w-[38%]')}>What it needs</th>
												<th scope="col" class={cn(th, 'w-[11%]')}>Waiting</th>
											</tr>
										</thead>
										<tbody>
											{#each visible as p (p.gate.id)}
												<tr
													data-item={p.gate.id}
													data-sel={currentId === p.gate.id}
													class="group cursor-pointer"
													onclick={() => choose(p)}
												>
													<td class={td}><AgentBadge role={p.gate.role} size="sm" /></td>
													<th scope="row" class={cn(td, 'text-left font-normal')}>
														<button
															type="button"
															aria-current={currentId === p.gate.id}
															class="block w-full text-left"
														>
															<span
																class="block truncate text-sm leading-5 font-medium group-data-[sel=true]:font-semibold"
															>
																{p.c.title}
															</span>
															<span class="block truncate text-xs leading-4 text-muted-foreground">
																<span class="font-semibold text-warning">
																	{gateLabels[p.gate.kind]}
																</span>
																· {p.gate.repo}
															</span>
														</button>
													</th>
													<td class={cn(td, 'truncate')}>{needsText(p) || p.gate.title}</td>
													<td class={td}>{@render age(p.gate.createdAt)}</td>
												</tr>
											{/each}
										</tbody>
									</table>
								</div>
							{/snippet}
						</CappedList>
					{/if}

					{#if ready.length}
						<h2 class={groupTitle}>
							Ready to push or post
							<span class={groupCount}>{ready.length}</span>
							<span class={groupNote}>Finished work that leaves Zunft with your ack</span>
						</h2>
						<CappedList
							items={ready}
							selectedIndex={ready.findIndex((p) => pickId(p) === currentId)}
							buttonClass="py-2 pr-5 pl-(--gx)"
						>
							{#snippet rows(visible)}
								<div class="overflow-x-auto">
									<table
										class="w-full min-w-[35rem] table-fixed border-separate border-spacing-0 text-[13px] leading-[18px]"
									>
										<thead>
											<tr>
												<th scope="col" class={cn(th, 'w-[9%]')}>
													<span class="sr-only">Agent</span>
												</th>
												<th scope="col" class={cn(th, 'w-[40%]')}>Decision</th>
												<th scope="col" class={cn(th, 'w-[13%]')}>Severity</th>
												<th scope="col" class={cn(th, 'w-[13%]')}>Change</th>
												<th scope="col" class={cn(th, 'w-[14%]')}>QA</th>
												<th scope="col" class={cn(th, 'w-[11%]')}>Waiting</th>
											</tr>
										</thead>
										<tbody>
											{#each visible as p (p.gate.id)}
												<tr
													data-item={p.gate.id}
													data-sel={currentId === p.gate.id}
													class="group cursor-pointer"
													onclick={() => choose(p)}
												>
													<td class={td}><AgentBadge role={p.gate.role} size="sm" /></td>
													<th scope="row" class={cn(td, 'text-left font-normal')}>
														<button
															type="button"
															aria-current={currentId === p.gate.id}
															class="block w-full text-left"
														>
															<span
																class="block truncate text-sm leading-5 font-medium group-data-[sel=true]:font-semibold"
															>
																{p.c.title}
															</span>
															<span class="block truncate text-xs leading-4 text-muted-foreground">
																{gateLabels[p.gate.kind]} · {p.c.repos.join(', ') || p.gate.repo}
															</span>
														</button>
													</th>
													<td class={td}>{@render severity(p.facts.severity)}</td>
													<td class={td}>
														{#if p.facts.comments !== null}
															<span class="text-xs">
																{p.facts.comments}
																{p.facts.comments === 1 ? 'comment' : 'comments'}
															</span>
														{:else if p.facts.files}
															<span class="inline-flex gap-1.5 font-mono text-xs">
																<span class="text-success">+{p.facts.added}</span>
																<span class="text-destructive">−{p.facts.deleted}</span>
															</span>
														{:else}
															<span class="text-muted-foreground">–</span>
														{/if}
													</td>
													<td
														class={cn(
															td,
															'truncate font-medium',
															p.facts.verdict && verdicts[p.facts.verdict].tone
														)}
													>
														{#if p.facts.verdict}
															{verdicts[p.facts.verdict].label}
														{:else}
															<span class="font-normal text-muted-foreground">–</span>
														{/if}
													</td>
													<td class={td}>{@render age(p.gate.createdAt)}</td>
												</tr>
											{/each}
										</tbody>
									</table>
								</div>
							{/snippet}
						</CappedList>
					{/if}

					{#if looseConsults.length}
						<h2 class={groupTitle}>
							Questions for an external model
							<span class={groupCount}>{looseConsults.length}</span>
							<span class={groupNote}>From agents on engineers' laptops</span>
						</h2>
						<CappedList
							items={looseConsults}
							selectedIndex={current?.kind === 'consult'
								? looseConsults.indexOf(current.consult)
								: -1}
							buttonClass="py-2 pr-5 pl-(--gx)"
						>
							{#snippet rows(visible)}
								<ul class="text-[13px] leading-[18px]">
									{#each visible as q (q.id)}
										<li>
											<button
												type="button"
												data-item={q.id}
												data-sel={currentId === q.id}
												aria-current={currentId === q.id}
												onclick={() => choose({ kind: 'consult', consult: q })}
												class="flex w-full items-center gap-3 border-b border-border/60 py-2 pr-5 pl-(--gx) text-left transition-colors hover:bg-muted data-[sel=true]:bg-secondary"
											>
												<span
													class="grid size-7 shrink-0 place-items-center rounded-lg bg-foreground text-background"
												>
													<MessageSquare class="size-4" />
												</span>
												<span class="flex min-w-0 flex-1 flex-col">
													<span class="truncate text-sm leading-5 font-medium">{q.question}</span>
													<span class="truncate text-xs leading-4 text-muted-foreground">
														<span class="font-semibold text-warning">{consultAsk[q.status]}</span>
														· {draftedBy(q)}, in no case
													</span>
												</span>
												{@render age(q.createdAt)}
											</button>
										</li>
									{/each}
								</ul>
							{/snippet}
						</CappedList>
					{/if}

					{#if looseDependencies.length}
						<h2 class={groupTitle}>
							Dependencies for later runs
							<span class={groupCount}>{looseDependencies.length}</span>
							<span class={groupNote}>No open case waits for these</span>
						</h2>
						<CappedList
							items={looseDependencies}
							selectedIndex={current?.kind === 'dependencies'
								? looseDependencies.indexOf(current.request)
								: -1}
							buttonClass="py-2 pr-5 pl-(--gx)"
						>
							{#snippet rows(visible)}
								<ul class="text-[13px] leading-[18px]">
									{#each visible as d (d.id)}
										<li>
											<button
												type="button"
												data-item={d.id}
												data-sel={currentId === d.id}
												aria-current={currentId === d.id}
												onclick={() => choose({ kind: 'dependencies', request: d })}
												class="flex w-full items-center gap-3 border-b border-border/60 py-2 pr-5 pl-(--gx) text-left transition-colors hover:bg-muted data-[sel=true]:bg-secondary"
											>
												<AgentBadge role={d.role} size="sm" />
												<span class="flex min-w-0 flex-1 flex-col">
													<span class="truncate font-mono text-[13px] leading-5 font-medium">
														{d.command}
													</span>
													<span class="truncate text-xs leading-4 text-muted-foreground">
														<span class="font-semibold text-warning">
															{gateLabels.dependencies}
														</span>
														· {d.repo}, in no open case
													</span>
												</span>
												{@render age(d.createdAt)}
											</button>
										</li>
									{/each}
								</ul>
							{/snippet}
						</CappedList>
					{/if}
				</nav>

				<section
					bind:this={detailEl}
					aria-label="The selected decision"
					class="min-h-0 min-w-0 flex-col overflow-y-auto max-lg:hidden lg:flex"
					style="--pad: 1.75rem"
				>
					{#if current?.kind === 'gate'}
						{#key current.gate.id}
							<div class="flex flex-1 animate-in flex-col duration-200 fade-in">
								<div class="flex flex-col gap-4 px-(--pad) pt-6 pb-4">
									<CaseHead c={current.c} as="h2">
										{#snippet kicker()}
											<AgentBadge role={current.gate.role} size="sm" />
											<span class="text-xs font-semibold tracking-[0.06em] text-warning uppercase">
												{gateLabels[current.gate.kind]}
											</span>
											<span class="flex-1"></span>
											<span class="text-xs tabular-nums">
												{flat.indexOf(current) + 1} of {flat.length}
											</span>
										{/snippet}
										{#snippet actions()}
											<a
												href={caseHref(current.c)}
												class="flex items-center gap-1 font-semibold text-primary hover:underline"
											>
												Open the case <ArrowRight class="size-3.5" />
											</a>
										{/snippet}
									</CaseHead>
									<StageRail c={current.c} />
								</div>
								<div class="flex flex-1 flex-col">
									<GateDetail
										gate={current.gate}
										caseId={current.c.id}
										finding={current.c.finding ?? null}
										keys
									/>
								</div>
							</div>
						{/key}
					{:else if current?.kind === 'consult'}
						{#key current.consult.id}
							<div class="flex flex-1 animate-in flex-col duration-200 fade-in">
								<ConsultDetail item={current.consult} keys />
							</div>
						{/key}
					{:else if current?.kind === 'dependencies'}
						{#key current.request.id}
							<div class="flex flex-1 animate-in flex-col pt-6 duration-200 fade-in">
								<LooseDependency item={current.request} keys>
									{#snippet kicker()}
										<AgentBadge role={current.request.role} size="sm" />
										<span class="text-xs font-semibold tracking-[0.06em] text-warning uppercase">
											{gateLabels.dependencies}
										</span>
										<span class="flex-1"></span>
										<span class="text-xs tabular-nums">
											{flat.indexOf(current) + 1} of {flat.length}
										</span>
									{/snippet}
								</LooseDependency>
							</div>
						{/key}
					{/if}
				</section>
			</div>
		{/if}
	{:else if tab === 'stuck'}
		{#if stuck.length === 0}
			<div class="grid flex-1 place-items-center p-8">
				<Empty.Root>
					<Empty.Header>
						<Empty.Title>Nothing is stuck</Empty.Title>
						<Empty.Description>
							A case shows here when a run failed and nothing moves in it any more, until someone
							starts the run again, adds work or closes the case.
						</Empty.Description>
					</Empty.Header>
				</Empty.Root>
			</div>
		{:else}
			<div
				class="grid min-h-0 flex-1 lg:grid-cols-[minmax(0,45rem)_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]"
			>
				<nav
					bind:this={listEl}
					aria-label="Stuck cases"
					class="min-h-0 min-w-0 overflow-y-auto pb-6 lg:border-r"
				>
					<h2 class={groupTitle}>
						A run failed and nothing moves
						<span class={groupCount}>{stuck.length}</span>
						<span class={groupNote}>Run it again, add a task or close the case</span>
					</h2>
					<CappedList
						items={stuck}
						selectedIndex={stuck.indexOf(stuckCase)}
						buttonClass="py-2 pr-5 pl-(--gx)"
					>
						{#snippet rows(visible)}
							<div class="overflow-x-auto">
								<table
									class="w-full min-w-[35rem] table-fixed border-separate border-spacing-0 text-[13px] leading-[18px]"
								>
									<thead>
										<tr>
											<th scope="col" class={cn(th, 'w-[9%]')}>
												<span class="sr-only">Agent</span>
											</th>
											<th scope="col" class={cn(th, 'w-[62%]')}>Case</th>
											<th scope="col" class={cn(th, 'w-[18%]')}>Stuck in</th>
											<th scope="col" class={cn(th, 'w-[11%]')}>Since</th>
										</tr>
									</thead>
									<tbody>
										{#each visible as c (c.id)}
											{@const where = c.stages.find((s) => s.state === 'failed')}
											<tr
												data-item={c.id}
												data-sel={stuckCase?.id === c.id}
												class="group cursor-pointer"
												onclick={() => selectStuck(c)}
											>
												<td class={td}>
													<StageMark role={where?.role ?? 'github'} />
												</td>
												<th scope="row" class={cn(td, 'text-left font-normal')}>
													<button
														type="button"
														aria-current={stuckCase?.id === c.id}
														class="block w-full text-left"
													>
														<span
															class="block truncate text-sm leading-5 font-medium group-data-[sel=true]:font-semibold"
														>
															{c.title}
														</span>
														<span class="block truncate text-xs leading-4 text-muted-foreground">
															<span class="font-semibold text-destructive">{c.summary}</span>
															· {c.repos.map(shortName).join(', ') || 'no repository yet'}
														</span>
													</button>
												</th>
												<td class={td}>{where?.label ?? '–'}</td>
												<td class={td}>{@render age(c.updatedAt)}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
						{/snippet}
					</CappedList>
				</nav>

				<section
					bind:this={detailEl}
					aria-label="The selected case"
					class="min-h-0 min-w-0 flex-col overflow-y-auto max-lg:hidden lg:flex"
					style="--pad: 1.75rem"
				>
					{#if stuckCase}
						{#key stuckCase.id}
							{@const where = stuckCase.stages.find((s) => s.state === 'failed')}
							<div class="flex flex-1 animate-in flex-col duration-200 fade-in">
								<div class="flex flex-col gap-4 px-(--pad) pt-6 pb-4">
									<CaseHead c={stuckCase} as="h2">
										{#snippet kicker()}
											<StageMark role={where?.role ?? 'github'} />
											<span
												class="text-xs font-semibold tracking-[0.06em] text-destructive uppercase"
											>
												Stuck in {where?.label ?? 'a stage'}
											</span>
											<span class="flex-1"></span>
											<span class="text-xs tabular-nums">
												{stuck.indexOf(stuckCase) + 1} of {stuck.length}
											</span>
										{/snippet}
										{#snippet actions()}
											<a
												href={caseHref(stuckCase)}
												class="flex items-center gap-1 font-semibold text-primary hover:underline"
											>
												Open the case <ArrowRight class="size-3.5" />
											</a>
										{/snippet}
									</CaseHead>
									<StageRail c={stuckCase} />
								</div>
								<StuckDetail c={stuckCase} />
							</div>
						{/key}
					{/if}
				</section>
			</div>
		{/if}
	{:else if tab === 'findings'}
		{#if triage.length === 0}
			<div class="grid flex-1 place-items-center p-8">
				<Empty.Root>
					<Empty.Header>
						<Empty.Title>No new findings</Empty.Title>
						<Empty.Description>
							Risks the Auditor finds wait here until someone opens a case for them or dismisses
							them.
							<a href={resolve('/(app)/knowledge/findings')} class="text-primary hover:underline">
								All findings
							</a>
						</Empty.Description>
					</Empty.Header>
				</Empty.Root>
			</div>
		{:else}
			<div
				class="grid min-h-0 flex-1 lg:grid-cols-[minmax(0,32rem)_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]"
			>
				<nav
					bind:this={listEl}
					aria-label="New findings"
					class="min-h-0 min-w-0 overflow-y-auto pb-6 lg:border-r"
				>
					<h2 class={groupTitle}>
						No case covers these yet
						<span class={groupCount}>{triage.length}</span>
						<span class={groupNote}>Open a case, or dismiss with a reason</span>
					</h2>
					<CappedList
						items={triage}
						selectedIndex={triage.indexOf(finding)}
						buttonClass="py-2 pr-5 pl-(--gx)"
					>
						{#snippet rows(visible)}
							<ul class="text-[13px] leading-[18px]">
								{#each visible as f (f.id)}
									<li>
										<button
											type="button"
											data-item={f.id}
											data-sel={finding?.id === f.id}
											aria-current={finding?.id === f.id}
											onclick={() => chooseFinding(f)}
											class="flex w-full items-center gap-3 border-b border-border/60 py-2 pr-5 pl-(--gx) text-left transition-colors hover:bg-muted data-[sel=true]:bg-secondary"
										>
											<AgentBadge
												role={f.judgement?.status === 'pending' ? 'compactor' : 'auditor'}
												size="sm"
											/>
											<span class="flex min-w-0 flex-1 flex-col">
												<span class="truncate text-sm leading-5 font-medium">{f.title}</span>
												<span class="truncate text-xs leading-4 text-muted-foreground">
													{f.repo} · {f.domain}{f.judgement?.status === 'pending'
														? ' · handled elsewhere?'
														: ''}
												</span>
											</span>
											{@render severity(f.severity)}
											{@render age(f.firstSeen)}
										</button>
									</li>
								{/each}
							</ul>
						{/snippet}
					</CappedList>
					<a
						href={resolve('/(app)/knowledge/findings')}
						class="mt-3 block px-(--gx) text-[13px] font-medium text-primary hover:underline"
					>
						All findings, also those decided
					</a>
				</nav>
				<section
					bind:this={detailEl}
					aria-label="The selected finding"
					class="min-h-0 min-w-0 flex-col overflow-y-auto max-lg:hidden lg:flex"
					style="--pad: 1.75rem"
				>
					{#if finding}
						{#key finding.id}
							<div class="flex flex-1 animate-in flex-col duration-200 fade-in">
								<FindingDetail {finding} />
							</div>
						{/key}
					{/if}
				</section>
			</div>
		{/if}
	{:else if tab === 'confirm'}
		<ConfirmQueue selected={param('confirm')} onselect={(id) => to({ confirm: id })} />
	{:else if tab === 'pipeline'}
		<div class="min-h-0 flex-1 overflow-auto px-(--gx) pt-4 pb-8">
			<p class="mb-3 text-[13px] leading-5 text-muted-foreground">
				Every open case, in the lane of its earliest unfinished stage. What waits for a person comes
				first in each lane, then what is stuck.
			</p>
			<div class="grid min-w-[60rem] grid-cols-[repeat(5,minmax(0,1fr))] items-start gap-3">
				{#each board as col (col.id)}
					<section
						aria-label={col.label}
						class="flex min-w-0 flex-col gap-2 rounded-xl bg-muted p-2.5"
					>
						<header class="flex items-center gap-2 px-1 py-0.5">
							<span
								class="size-2.5 shrink-0 rounded-full"
								style:background={stageColor(col.role)}
								aria-hidden="true"
							></span>
							<h2 class="font-sans text-sm leading-5 font-semibold tracking-normal">{col.label}</h2>
							<span class="truncate text-xs text-muted-foreground">{col.who}</span>
							<span class="flex-1"></span>
							<span
								class="rounded-full bg-background px-2 text-xs leading-5 font-semibold tabular-nums"
							>
								{col.cases.length}
							</span>
						</header>
						<CappedList items={col.cases} {shown} buttonClass="rounded-lg p-1">
							{#snippet rows(visible)}
								{#each visible as c (c.id)}
									<a
										href={caseHref(c)}
										class="flex flex-col gap-1 rounded-lg border bg-background px-3 py-2.5 transition-colors hover:border-primary/60"
									>
										<span class="line-clamp-2 text-[13px] leading-[18px] font-medium">
											{c.title}
										</span>
										<span class="truncate text-xs leading-4 text-muted-foreground">
											{c.repos.map(shortName).join(', ') || 'no repository yet'}
										</span>
										<span
											class={cn(
												'flex items-start gap-1.5 text-xs leading-4 font-semibold',
												c.gates.length
													? 'text-warning'
													: (stateTone[c.state] ?? 'text-muted-foreground')
											)}
										>
											<span
												class={cn(
													'mt-[5px] size-1.5 shrink-0 rounded-full',
													stateDot[c.gates.length ? 'you' : c.state] ?? 'bg-muted-foreground/40'
												)}
												aria-hidden="true"
											></span>
											<span class="line-clamp-2 capitalize-first">{standing(c)}</span>
										</span>
									</a>
								{:else}
									<span class="px-1 py-2 text-xs text-muted-foreground">No case here.</span>
								{/each}
							{/snippet}
						</CappedList>
					</section>
				{/each}
			</div>
		</div>
	{:else}
		<div class="min-h-0 flex-1 overflow-y-auto pb-8">
			{#if ended.length === 0}
				<p class="px-(--gx) py-6 text-sm text-muted-foreground">Nothing ended this week yet.</p>
			{:else}
				<CappedList items={ended} buttonClass="py-2 pr-5 pl-(--gx)">
					{#snippet rows(visible)}
						<div class="overflow-x-auto">
							<table
								class="w-full min-w-[44rem] table-fixed border-separate border-spacing-0 text-[13px] leading-[18px]"
							>
								<thead>
									<tr>
										<th scope="col" class={cn(th, 'w-[52%] pt-4')}>Case</th>
										<th scope="col" class={cn(th, 'w-[16%] pt-4')}>Stages</th>
										<th scope="col" class={cn(th, 'w-[20%] pt-4')}>How it ended</th>
										<th scope="col" class={cn(th, 'w-[12%] pt-4')}>Ended</th>
									</tr>
								</thead>
								<tbody>
									{#each visible as c (c.id)}
										<tr class="group cursor-pointer" onclick={() => goto(caseHref(c))}>
											<th scope="row" class={cn(td, 'text-left font-normal')}>
												<a href={caseHref(c)} class="block">
													<span class="block truncate text-sm leading-5 font-medium">
														{c.title}
													</span>
													<span class="block truncate text-xs leading-4 text-muted-foreground">
														{c.repos.join(', ') || 'no repository yet'} · {caseOrigin(c)}
													</span>
												</a>
											</th>
											<td class={td}><StageStrip stages={c.stages} /></td>
											<td class={cn(td, 'truncate')}>{c.summary}</td>
											<td class={td}>{@render age(c.endedAt ?? c.updatedAt)}</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</div>
					{/snippet}
				</CappedList>
			{/if}
		</div>
	{/if}
</div>
