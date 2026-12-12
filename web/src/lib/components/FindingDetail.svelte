<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import CodeEvidence from '#lib/components/CodeEvidence.svelte';
	import { api, unwrap, type Finding } from '#lib/api/client.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// A finding with its decisions (D81): engineers turn it into a task (which acknowledges it),
	// acknowledge, resolve or dismiss it with a reason; a dismissed one stays dismissed when the
	// Auditor reports it again.
	let { finding: f }: { finding: Finding } = $props();

	const qc = useQueryClient();
	let dismissing = $state(false);
	let reason = $state('');
	let busy = $state(false);

	async function decide(status: Finding['status'], why = '') {
		busy = true;
		try {
			await unwrap(
				api.POST('/api/findings/{id}/status', {
					params: { path: { id: f.id } },
					body: { status, reason: why }
				})
			);
			dismissing = false;
			reason = '';
			void qc.invalidateQueries({ queryKey: ['findings'] });
			const done = {
				acknowledged: 'Acknowledged.',
				resolved: 'Marked resolved.',
				dismissed: 'Dismissed.',
				new: 'Reopened.'
			};
			toast.success(done[status]);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	// The Compactor's judgement (D90): handled in a related repository, waiting for a person.
	const j = $derived(f.judgement ?? null);
	async function judge(accept: boolean) {
		if (!j) return;
		busy = true;
		try {
			const path = accept
				? '/api/finding-judgements/{id}/accept'
				: '/api/finding-judgements/{id}/keep';
			await unwrap(api.POST(path, { params: { path: { id: j.id } } }));
			for (const key of ['findings', 'finding-judgements']) {
				void qc.invalidateQueries({ queryKey: [key] });
			}
			toast.success(
				accept
					? 'Dismissed with the Compactor’s reason. The next audit reads it.'
					: 'Kept. The Compactor checks it again only when someone asks it to.'
			);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	function makeTask() {
		const where = f.evidence
			.filter((e) => e.path)
			.map((e) => {
				const at = `${e.path}${e.line ? `:${e.line}` : ''}`;
				return e.label.includes(e.path ?? '') ? `- ${e.label}` : `- ${at}: ${e.label}`;
			})
			.join('\n');
		openNewTask({
			role: 'engineer',
			findingId: f.id,
			repoName: f.repo,
			title: f.title,
			description: [f.explanation, f.fix && `How to fix it: ${f.fix}`, where && `Where:\n${where}`]
				.filter(Boolean)
				.join('\n\n')
		});
	}

	const severity = {
		high: { dot: 'bg-destructive', text: 'text-destructive', label: 'High' },
		medium: { dot: 'bg-warning', text: 'text-warning', label: 'Medium' },
		low: { dot: 'bg-muted-foreground/50', text: 'text-muted-foreground', label: 'Low' }
	};
	const sev = $derived(severity[f.severity] ?? severity.low);
	const chip = 'inline-flex items-center rounded-full bg-muted px-2.5 py-0.5';
	// The kind of finding: the Auditor's category, or the rule of a finding from before (D81).
	const category = $derived(f.detector.replace(/^auditor:/, ''));
	const byAgent = $derived(f.detector.startsWith('auditor'));
	const open = $derived(f.status === 'new' || f.status === 'acknowledged');
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-5 backdrop-blur">
	<div class="flex items-center gap-2.5 text-sm text-muted-foreground">
		{#if byAgent}<AgentBadge role="auditor" size="sm" />{/if}
		<span>
			{#if byAgent}<span class="font-semibold text-foreground">Auditor</span> found a risk{:else}A
				check found a risk{/if}{f.repo ? ` in ${f.repo}` : ''}
		</span>
		<span class="ml-auto">{timeAgo(f.firstSeen)}</span>
	</div>
	<h2 class="mt-2.5 text-[1.75rem] leading-tight font-bold">{f.title}</h2>
	<div class="mt-2.5 flex flex-wrap items-center gap-1.5 text-xs">
		<span class={cn(chip, 'font-semibold', sev.text)}>
			<span class={cn('mr-1.5 size-1.5 rounded-full', sev.dot)}></span>
			{sev.label}
		</span>
		<span class={chip}>{f.domain}</span>
		{#if category !== f.domain}<span class={chip}>{category}</span>{/if}
		{#each f.services as s (s)}<span class={chip}>{s}</span>{/each}
		<span class="ml-1 text-muted-foreground">last seen {timeAgo(f.lastSeen)}</span>
	</div>
	<div class="mt-4 flex flex-wrap gap-2">
		{#if open}
			{#if f.task}
				<Button href={resolve('/(app)/work/tasks/[id]', { id: f.task.id })}>Open its ticket</Button>
			{:else}
				<Button disabled={busy} onclick={makeTask}>Open a case</Button>
			{/if}
			{#if f.status === 'new'}
				<Button variant="outline" disabled={busy} onclick={() => decide('acknowledged')}>
					Acknowledge
				</Button>
			{/if}
			<Button variant="outline" disabled={busy} onclick={() => decide('resolved')}>Resolved</Button>
			<Button variant="ghost" disabled={busy} onclick={() => (dismissing = !dismissing)}>
				Dismiss
			</Button>
		{:else}
			<Button variant="outline" disabled={busy} onclick={() => decide('new')}>Reopen</Button>
		{/if}
	</div>
	{#if dismissing}
		<form
			class="mt-3 flex flex-col gap-2"
			onsubmit={(e) => {
				e.preventDefault();
				void decide('dismissed', reason);
			}}
		>
			<Textarea
				bind:value={reason}
				required
				maxlength={1000}
				rows={2}
				aria-label="Why dismiss it?"
				placeholder="Why dismiss it? e.g. The platform team owns this service."
			/>
			<div class="flex items-center justify-between gap-2">
				<span class="text-xs text-muted-foreground">
					It stays dismissed when the Auditor reports it again.
				</span>
				<div class="flex gap-2">
					<Button type="button" variant="ghost" onclick={() => (dismissing = false)}>Cancel</Button>
					<Button type="submit" variant="destructive" disabled={busy || !reason.trim()}>
						Dismiss
					</Button>
				</div>
			</div>
		</form>
	{/if}
</header>
<div class="flex flex-col gap-5 px-6 py-5 text-sm">
	{#if f.status === 'dismissed'}
		<p class="rounded-lg bg-muted px-3 py-2">
			Dismissed by {f.decidedBy}: <span class="italic">{f.reason}</span>
		</p>
	{:else if f.status === 'resolved'}
		<p class="rounded-lg bg-muted px-3 py-2">
			Resolved {f.resolvedAt ? timeAgo(f.resolvedAt) : ''}{f.decidedBy
				? ` by ${f.decidedBy}.`
				: `: ${f.reason || 'the check no longer sees it.'}`}
		</p>
	{/if}
	{#if j && j.status === 'pending' && open}
		<section
			aria-label="The Compactor's judgement"
			class="flex flex-col gap-3 rounded-xl border border-agent-compactor/40 bg-agent-compactor/5 p-4"
		>
			<p class="flex items-center gap-2.5">
				<AgentBadge role="compactor" size="sm" />
				<span>
					<span class="font-semibold">Compactor:</span> probably handled in
					<span class="font-semibold">{j.evidence?.repo ?? 'a related repository'}</span>
				</span>
			</p>
			<p class="leading-relaxed">{j.reason}</p>
			{#if j.evidence}<CodeEvidence e={j.evidence} />{/if}
			<div class="flex flex-wrap gap-2">
				<Button disabled={busy} onclick={() => judge(true)}>Dismiss: handled there</Button>
				<Button variant="outline" disabled={busy} onclick={() => judge(false)}>Still holds</Button>
			</div>
		</section>
	{:else if j && (j.status === 'noted' || j.status === 'kept')}
		<p class="flex items-start gap-2 text-muted-foreground">
			<AgentBadge role="compactor" size="sm" />
			<span>
				{#if j.status === 'kept'}
					The Compactor thought a related repository handles it; an engineer said it holds.
				{:else if j.verdict === 'holds'}
					The Compactor checked it against the related repositories: none handles it. {j.reason}
				{:else}
					The Compactor couldn't tell whether a related repository handles it. {j.reason}
				{/if}
			</span>
		</p>
	{/if}
	{#if f.task}
		<!-- The task made from it: by a person, or by Zunft while the model had room (D95). -->
		<p class="flex items-start gap-2 text-muted-foreground">
			<AgentBadge role="engineer" size="sm" />
			<span>
				{#if f.task.automatic && (f.task.runStatus === 'queued' || f.task.runStatus === 'running')}
					Zunft gave the Engineer this finding on its own, while the model had room; it's working on
					a fix.
				{:else if f.task.automatic}
					Zunft gave the Engineer this finding on its own, while the model had room.
				{:else}
					A task was made from it.
				{/if}
				<a
					href={resolve('/(app)/work/tasks/[id]', { id: f.task.id })}
					class="text-primary hover:underline"
				>
					Open the task
				</a>
			</span>
		</p>
	{/if}
	<p class="text-base leading-relaxed">{f.explanation}</p>
	{#if f.fix}
		<div>
			<h3 class="font-semibold">How to fix it</h3>
			<p class="mt-1 leading-relaxed">{f.fix}</p>
		</div>
	{/if}
	{#if f.evidence.length}
		<div>
			<h3 class="font-semibold">Evidence</h3>
			<ul class="mt-1.5 flex flex-col gap-2">
				{#each f.evidence as e, i (i)}
					<li><CodeEvidence {e} /></li>
				{/each}
			</ul>
		</div>
	{/if}
	{#if byAgent}
		<p class="text-xs text-muted-foreground">
			Found by the Auditor; Zunft opened the file and checked the line.
			{#if f.runId}
				<a href={resolve('/(app)/guild/runs/[id]', { id: f.runId })} class="text-primary underline">
					See the run
				</a>
			{/if}
		</p>
	{/if}
</div>
