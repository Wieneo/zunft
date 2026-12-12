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
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import StageMark from '#lib/components/cases/StageMark.svelte';
	import BackLink from '#lib/components/BackLink.svelte';
	import CaseHead from '#lib/components/cases/CaseHead.svelte';
	import StageRail from '#lib/components/cases/StageRail.svelte';
	import GateDetail from '#lib/components/cases/GateDetail.svelte';
	import MergeWait from '#lib/components/cases/MergeWait.svelte';
	import DesignView from '#lib/components/cases/DesignView.svelte';
	import { api, unwrap, type CaseGate, type CaseStage } from '#lib/api/client.js';
	import { caseQuery } from '#lib/queries.js';
	import StateIcon from '#lib/components/cases/StateIcon.svelte';
	import { compress, gateLabels, stageStanding, waitsForMerge, type CaseLine } from '#lib/cases.js';
	import { agentOf } from '#lib/agents.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { formatDateTime, formatDuration, formatTime, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// A case (D101) as one story, stage by stage from its trigger to done: what was found, the
	// design, the tasks, QA's review, what waits to ship, the check afterwards. A decision that
	// waits sits in the stage it belongs to, with its bar in reach while the page scrolls. The
	// page opens like the case does in Work: the same head, the same rail of stages.
	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const query = createQuery(() => caseQuery(id));
	const c = $derived(query.data);

	let log = $state<HTMLDetailsElement | null>(null);
	let closing = $state(false);
	let reason = $state('');
	let busy = $state(false);

	async function act(fn: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			await fn();
			for (const key of [['case', id], ['cases'], ['runs']]) {
				void qc.invalidateQueries({ queryKey: key });
			}
			toast.success(done);
			return true;
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
			return false;
		} finally {
			busy = false;
		}
	}
	async function close(e: SubmitEvent) {
		e.preventDefault();
		const ok = await act(
			() =>
				unwrap(api.POST('/api/cases/{id}/close', { params: { path: { id } }, body: { reason } })),
			'Case closed.'
		);
		if (ok) closing = false;
	}
	const rerun = (ticket: string) =>
		act(
			() => unwrap(api.POST('/api/work-items/{id}/run', { params: { path: { id: ticket } } })),
			'The Engineer has started.'
		);
	const reviewAgain = (review: string) =>
		act(
			() =>
				unwrap(api.POST('/api/review-requests/{id}/review', { params: { path: { id: review } } })),
			'QA reviews it again.'
		);

	const short = (ref: string) => (/^[0-9a-f]{40}$/.test(ref) ? ref.slice(0, 8) : ref);
	const agents = ['indexer', 'auditor', 'architect', 'engineer', 'qa', 'compactor'];
	const who = (role: string) =>
		agents.includes(role) ? agentOf(role).name : role === 'github' ? 'GitHub' : role;

	// The decisions of a stage. A design is decided in its own view, in the design's stage.
	const gatesOf = (stage: string) =>
		(c?.gates ?? []).filter((g) => g.stage === stage && g.kind !== 'design');
	const stray = $derived(
		(c?.gates ?? []).filter(
			(g) => g.kind !== 'design' && !(c?.stages ?? []).some((s) => s.name === g.stage)
		)
	);
	// What the finding says stands in its own stage, so a decision here doesn't repeat it.

	const pulls = $derived([
		...(c?.tickets ?? []).flatMap((t) =>
			(t.pullRequests?.length ? t.pullRequests : t.pullRequest ? [t.pullRequest] : []).map(
				(pr) => ({ pr, repo: t.repo.name })
			)
		),
		...(c?.reviews ?? []).flatMap((r) =>
			r.pullRequest ? [{ pr: r.pullRequest, repo: r.repo.name }] : []
		)
	]);
	const reviewed = $derived((c?.tickets ?? []).filter((t) => t.changeSet?.qa?.review));
	const design = $derived(c?.design ?? null);
	const chosen = $derived(
		design && design.chosen !== null ? design.versions.at(-1)?.options[design.chosen] : null
	);

	// Everything that happened, a line per run, by day, newest first.
	const lines = $derived(compress(c?.timeline ?? []));
	const days = $derived.by(() => {
		const out: { day: string; lines: CaseLine[] }[] = [];
		const fmt = new Intl.DateTimeFormat('en-GB', {
			weekday: 'long',
			day: 'numeric',
			month: 'long'
		});
		for (const l of lines) {
			const day = fmt.format(new Date(l.at));
			if (out.at(-1)?.day !== day) out.push({ day, lines: [] });
			out.at(-1)!.lines.push(l);
		}
		return out;
	});
	const people = $derived([
		...new Set((c?.timeline ?? []).filter((e) => e.role === 'person').map((e) => e.who))
	]);
	const runs = $derived(
		new Set((c?.timeline ?? []).flatMap((e) => (e.runId ? [e.runId] : []))).size
	);

	const findingHref = $derived(
		`${resolve('/(app)/knowledge/findings')}?id=${c?.finding?.id ?? ''}` as ResolvedPathname
	);
	const itemState: Record<string, string> = {
		you: 'font-semibold text-warning',
		failed: 'text-destructive',
		active: 'text-primary',
		done: 'text-success'
	};
	const noteTone: Record<string, string> = {
		you: 'font-semibold text-warning',
		failed: 'font-semibold text-destructive',
		active: 'font-semibold text-primary',
		done: 'text-success'
	};
	const sevTone = {
		high: 'text-destructive',
		medium: 'text-warning',
		low: 'text-muted-foreground'
	} as const;
	const verdictWords = {
		approve: 'approved',
		comment: 'commented on',
		request_changes: 'asks for changes in'
	} as const;
	const th =
		'border-b pb-1.5 pr-3 text-left text-[11px] leading-[14px] font-semibold tracking-[0.06em] text-muted-foreground uppercase';
	const td = 'border-b border-border/60 py-2 pr-3 align-middle';
</script>

{#snippet marker(s: CaseStage)}
	{#if s.state === 'pending'}
		<span
			class="size-7 shrink-0 rounded-full border-2 border-dashed border-input"
			aria-hidden="true"
		></span>
	{:else if s.state === 'you'}
		<span
			class="grid size-7 shrink-0 place-items-center rounded-full bg-attention-soft shadow-[inset_0_0_0_2px_var(--attention)]"
			aria-hidden="true"
		>
			<span class="size-2 rounded-full bg-attention"></span>
		</span>
	{:else}
		<span
			class={cn(
				'shrink-0 rounded-lg',
				s.state === 'failed' && 'ring-2 ring-destructive ring-offset-2 ring-offset-background',
				s.state === 'active' &&
					(agents.includes(s.role)
						? ['live-dot', agentOf(s.role).text]
						: 'live-dot text-foreground')
			)}
		>
			<StageMark role={s.role} />
		</span>
	{/if}
{/snippet}

{#snippet decisions(list: CaseGate[])}
	{#each list as g (g.id)}
		<section aria-label={gateLabels[g.kind]} class="flex flex-col">
			<GateDetail gate={g} caseId={id} />
		</section>
	{/each}
{/snippet}

<svelte:head><title>{c ? c.title : 'Case'} · Zunft</title></svelte:head>

{#if c}
	<div class="mx-auto max-w-[76rem]">
		<CaseHead {c}>
			{#snippet kicker()}
				<BackLink href={resolve('/(app)/work')} label="Back to Work" />
			{/snippet}
			{#snippet actions()}
				{#if c.status !== 'closed' && c.kind !== 'review' && !c.design}
					<Button
						variant="outline"
						size="sm"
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
						size="sm"
						onclick={() =>
							openNewTask({
								role: 'engineer',
								caseId: c.id,
								caseTitle: c.title,
								repoName: c.repos[0]
							})}
					>
						<Plus /> Add a task
					</Button>
				{/if}
				{#if c.status !== 'closed'}
					<Button variant="ghost" size="sm" onclick={() => (closing = !closing)}>
						Close the case
					</Button>
				{/if}
			{/snippet}
		</CaseHead>

		{#if closing}
			<form onsubmit={close} class="mt-4 flex flex-col gap-2 border-t pt-4">
				<Textarea
					bind:value={reason}
					maxlength={1000}
					rows={2}
					aria-label="Why close it?"
					placeholder="Why does nobody work on it any more? e.g. We replace the service next quarter."
				/>
				<div class="flex flex-wrap items-center justify-between gap-2">
					<span class="text-[13px] text-muted-foreground">
						Nothing is cancelled: runs finish and pushes keep waiting until someone decides them.
					</span>
					<div class="flex gap-2">
						<Button type="button" variant="ghost" onclick={() => (closing = false)}>Cancel</Button>
						<Button type="submit" variant="destructive" disabled={busy}>Close</Button>
					</div>
				</div>
			</form>
		{/if}
	</div>

	<div class="sticky top-[calc(var(--bar)+1px)] z-20 bleed-x mt-5 border-b bg-background">
		<div class="mx-auto max-w-[76rem]"><StageRail {c} anchors /></div>
	</div>

	<div class="mx-auto flex max-w-[76rem] flex-wrap items-start gap-x-14 gap-y-8 pt-8">
		<div class="flex min-w-0 flex-[999_1_40rem] flex-col">
			<ol>
				{#each c.stages as s (s.name)}
					<li id={s.name} class="grid scroll-mt-40 grid-cols-[1.75rem_minmax(0,1fr)] gap-x-4">
						<div class="flex flex-col items-center gap-1.5">
							{@render marker(s)}
							<span class="w-0.5 flex-1 bg-border" aria-hidden="true"></span>
						</div>
						<div class="flex min-w-0 flex-col gap-3 pb-8">
							<div class="flex flex-wrap items-baseline gap-x-3">
								<h2
									class={cn(
										'text-lg leading-7 font-bold',
										s.state === 'you' && 'text-warning',
										s.state === 'pending' && 'text-muted-foreground'
									)}
								>
									{s.label}
								</h2>
								<span class="flex items-center gap-1.5 text-xs leading-5 text-muted-foreground">
									{who(s.role)} ·
									<span class={cn('flex items-center gap-1', noteTone[s.state])}>
										<StateIcon state={s.state} />
										<span class="capitalize-first">{stageStanding(c, s)}</span>
									</span>
								</span>
							</div>

							{#if s.name === 'audit'}
								{#if c.finding}
									{@const f = c.finding}
									<p class="max-w-[46rem] text-sm leading-6">{f.explanation}</p>
									{#if f.evidence?.[0]?.path}
										<p class="font-mono text-xs leading-5 text-muted-foreground">
											{f.evidence[0].path}{f.evidence[0].line ? `:${f.evidence[0].line}` : ''}
										</p>
									{/if}
									<p class="text-[13px] leading-5 text-muted-foreground">
										<span class={cn('font-semibold capitalize', sevTone[f.severity])}>
											{f.severity}
										</span>
										· {f.domain} · {f.repo} ·
										<a href={findingHref} class="font-medium text-primary hover:underline">
											The whole finding
										</a>
									</p>
								{/if}
							{:else if s.name === 'design'}
								{#if design && design.status === 'approved'}
									<p class="max-w-[46rem] text-sm leading-6">
										{#if chosen}
											<b class="font-semibold">{chosen.title}.</b>
											{chosen.approach}
										{/if}
									</p>
									<p class="text-[13px] leading-5 text-muted-foreground">
										{design.versions.at(-1)?.options.length ?? 0} options ·
										{design.decidedBy
											? `approved by ${design.decidedBy}`
											: 'approved'}{design.decidedAt ? ` ${timeAgo(design.decidedAt)}` : ''}
									</p>
									<details class="text-sm">
										<summary class="cursor-pointer py-1 font-medium text-primary hover:underline">
											The whole design, with the code each option rests on
										</summary>
										<div class="mt-2 border-l-2 border-agent-architect/40 pl-4">
											<DesignView {design} />
										</div>
									</details>
								{:else if design}
									<DesignView {design} />
								{/if}
							{:else if s.name === 'implement'}
								{#if c.tickets.length}
									<div class="overflow-x-auto">
										<table
											class="w-full min-w-[32rem] table-fixed border-separate border-spacing-0 text-[13px] leading-[18px]"
										>
											<thead>
												<tr>
													<th scope="col" class={cn(th, 'w-[44%]')}>Task</th>
													<th scope="col" class={cn(th, 'w-[24%]')}>Repository</th>
													<th scope="col" class={cn(th, 'w-[12%]')}>Change</th>
													<th scope="col" class={cn(th, 'w-[20%]')}>Where it stands</th>
												</tr>
											</thead>
											<tbody>
												{#each c.tickets as t (t.id)}
													{@const files = [
														...(t.changeSet?.files ?? []),
														...(t.changeSet?.repos ?? []).flatMap((p) => p.files)
													]}
													<tr>
														<th scope="row" class={cn(td, 'text-left font-normal')}>
															<a
																href={resolve('/(app)/work/tasks/[id]', { id: t.id })}
																class="font-medium hover:underline"
															>
																{t.title}
															</a>
														</th>
														<td class={cn(td, 'truncate font-mono text-xs')}>
															{[t.repo.name, ...(t.changeSet?.repos ?? []).map((p) => p.repo)].join(
																', '
															)}
														</td>
														<td class={td}>
															{#if files.length}
																<span class="inline-flex gap-1.5 font-mono text-xs">
																	<span class="text-success">
																		+{files.reduce((n, f) => n + f.added, 0)}
																	</span>
																	<span class="text-destructive">
																		−{files.reduce((n, f) => n + f.deleted, 0)}
																	</span>
																</span>
															{:else}
																<span class="text-muted-foreground">–</span>
															{/if}
														</td>
														<td class={cn(td, itemState[t.state])}>{t.status}</td>
													</tr>
												{/each}
											</tbody>
										</table>
									</div>
								{/if}
								{#each c.tickets.filter((t) => t.state === 'failed') as t (t.id)}
									<div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px] leading-5">
										<span class="min-w-0 flex-[1_1_20rem] text-destructive">
											{t.latestRun?.error || t.status}
										</span>
										<Button size="sm" variant="outline" disabled={busy} onclick={() => rerun(t.id)}>
											Run the Engineer again
										</Button>
									</div>
								{/each}
							{:else if s.name === 'review'}
								{#each reviewed as t (t.id)}
									{@const r = t.changeSet.qa.review}
									<p class="max-w-[46rem] text-sm leading-6">
										<b
											class={cn('font-semibold', r.verdict === 'request_changes' && 'text-warning')}
										>
											QA {verdictWords[r.verdict]}
											{t.repo.name}{t.changeSet.qaRounds
												? `, after ${t.changeSet.qaRounds} ${t.changeSet.qaRounds === 1 ? 'revision' : 'revisions'}`
												: ''}.
										</b>
										<span class="line-clamp-3">{r.summary}</span>
									</p>
								{/each}
								{#each c.reviews as r (r.id)}
									<div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-[13px] leading-5">
										<a
											href={resolve('/(app)/work/reviews/[id]', { id: r.id })}
											class="min-w-0 flex-[1_1_16rem] font-medium hover:underline"
										>
											{r.title}
											<span class="font-mono text-xs font-normal text-muted-foreground">
												{r.repo.name} · {short(r.base)}…{short(r.head)}
											</span>
										</a>
										<span class={itemState[r.state]}>{r.status}</span>
										{#if r.state === 'failed'}
											<Button
												size="sm"
												variant="outline"
												disabled={busy}
												onclick={() => reviewAgain(r.id)}
											>
												Review again
											</Button>
										{/if}
									</div>
								{/each}
							{:else if s.name === 'ship' || s.name === 'post'}
								{#each c.tickets.filter(waitsForMerge) as t (t.id)}
									<MergeWait
										taskId={t.id}
										title={c.tickets.length > 1 ? t.title : ''}
										branch={t.changeSet?.branch ?? ''}
										into={t.repo.defaultBranch}
									/>
								{/each}
								{#each pulls as p (p.pr.id)}
									<a
										href={p.pr.url}
										target="_blank"
										rel="external noopener noreferrer"
										class="flex items-center gap-1.5 self-start text-[13px] leading-5 font-medium text-primary hover:underline"
									>
										Pull request #{p.pr.number} in {p.repo}, {p.pr.draft && p.pr.state === 'open'
											? 'draft'
											: p.pr.state}
										<ExternalLink class="size-3.5" />
									</a>
								{/each}
							{:else if s.name === 'verify'}
								<p class="max-w-[46rem] text-sm leading-6 text-muted-foreground">
									{#if s.state === 'pending'}
										Once the work is merged, the Auditor checks the finding again on the default
										branch. If it is gone, the case closes by itself; if it still holds, the case
										comes back to you.
									{:else if c.check?.status === 'resolved'}
										The Auditor checked again and no longer sees the finding.
									{:else if c.check?.status === 'checking'}
										The Auditor checks the finding again on the default branch.
									{:else if c.check?.status === 'failed'}
										The Auditor's check failed{c.check.reason ? `: ${c.check.reason}` : '.'}
									{:else if !c.check}
										Once the work is merged, the Auditor checks the finding again on the default
										branch. If it is gone, the case closes by itself; if it still holds, the case
										comes back to you.
									{/if}
								</p>
							{/if}

							{@render decisions(gatesOf(s.name))}
						</div>
					</li>
				{/each}
			</ol>

			{#if stray.length}
				<section aria-label="Waits for you" class="flex flex-col gap-3 pb-8">
					<h2 class="text-lg leading-7 font-bold text-warning">Waits for you</h2>
					{@render decisions(stray)}
				</section>
			{/if}

			<details bind:this={log} id="happened" class="scroll-mt-40 border-t pt-4">
				<summary class="cursor-pointer text-sm font-semibold">
					Everything that happened
					<span class="font-normal text-muted-foreground">
						· {lines.length}
						{lines.length === 1 ? 'line' : 'lines'}
					</span>
				</summary>
				{#each days as d (d.day)}
					<h3
						class="mt-4 mb-1 text-[11px] leading-[14px] font-semibold tracking-[0.06em] text-muted-foreground uppercase"
					>
						{d.day}
					</h3>
					<ol class="text-[13px] leading-5">
						{#each d.lines as l, i (l.at + i)}
							<li
								class="grid grid-cols-[3rem_minmax(0,1fr)] gap-x-3 border-b border-border/60 py-1.5"
							>
								<time
									datetime={l.at}
									title={formatDateTime(l.at)}
									class="text-xs leading-5 text-muted-foreground tabular-nums"
								>
									{formatTime(l.at)}
								</time>
								<span class="min-w-0">
									<b class="font-semibold">{l.who}</b>
									<span class={cn(l.text === 'failed' && 'text-destructive')}>
										{l.text}{l.times > 1 ? ` ${l.times} times` : ''}{l.since
											? ` after ${formatDuration(l.since, l.at)}`
											: ''}
									</span>
									{#if l.detail}
										<span class="text-muted-foreground">· {l.detail}</span>
									{/if}
									{#if l.runId}
										·
										<a
											href={resolve('/(app)/guild/runs/[id]', { id: l.runId })}
											class="text-primary hover:underline"
										>
											the run
										</a>
									{/if}
								</span>
							</li>
						{/each}
					</ol>
				{/each}
			</details>
		</div>

		<aside
			aria-label="About the case"
			class="flex min-w-0 flex-[1_1_16rem] flex-col gap-3 lg:sticky lg:top-40 lg:max-w-80"
		>
			<p
				class="text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
			>
				This case
			</p>
			<dl class="grid grid-cols-[5.75rem_minmax(0,1fr)] gap-x-3 gap-y-2.5 text-[13px] leading-5">
				<dt class="text-muted-foreground">Status</dt>
				<dd class="first-letter:uppercase">
					{c.status === 'closed' ? 'Closed' : c.state === 'done' ? 'Done' : c.summary}
				</dd>
				<dt class="text-muted-foreground">Opened</dt>
				<dd>{formatDateTime(c.createdAt)}{c.createdBy ? `, by ${c.createdBy}` : ', by Zunft'}</dd>
				{#if c.endedAt}
					<dt class="text-muted-foreground">{c.status === 'closed' ? 'Closed' : 'Done'}</dt>
					<dd>{formatDateTime(c.endedAt)}{c.closedBy ? `, by ${c.closedBy}` : ''}</dd>
				{/if}
				<dt class="text-muted-foreground">Repositories</dt>
				<dd class="[overflow-wrap:anywhere]">{c.repos.join(', ') || '–'}</dd>
				{#if people.length}
					<dt class="text-muted-foreground">People</dt>
					<dd>{people.join(', ')}</dd>
				{/if}
				<dt class="text-muted-foreground">Work so far</dt>
				<dd>{runs} {runs === 1 ? 'run' : 'runs'}</dd>
			</dl>
			{#if c.closeReason}
				<p class="border-l-2 pl-3 text-[13px] leading-5 italic">{c.closeReason}</p>
			{/if}
			<a
				href="#happened"
				onclick={(e) => {
					e.preventDefault();
					if (log) {
						log.open = true;
						log.scrollIntoView({ block: 'start', behavior: 'smooth' });
					}
				}}
				class="border-t pt-3 text-[13px] font-medium text-primary hover:underline"
			>
				Everything that happened
			</a>
		</aside>
	</div>
{:else if query.isError}
	<p class="text-destructive">{query.error.message}</p>
{:else}
	<div
		class="mx-auto flex max-w-[76rem] flex-col gap-4"
		aria-busy="true"
		aria-label="Loading the case"
	>
		<Skeleton class="h-5 w-32" />
		<Skeleton class="h-10 w-2/3" />
		<Skeleton class="h-14 w-full" />
	</div>
{/if}
