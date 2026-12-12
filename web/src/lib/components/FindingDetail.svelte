<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import CodeEvidence from '#lib/components/CodeEvidence.svelte';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import { api, unwrap, type Finding } from '#lib/api/client.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { cn } from '#lib/utils.js';

	// A finding with its decisions (D81): engineers turn it into a task (which acknowledges it),
	// acknowledge, resolve or dismiss it with a reason; a dismissed one stays dismissed when the
	// Auditor reports it again. It opens like a case does: a line above the title, the title, then
	// where it stands; what one can do with it is on the bar below.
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
	// The kind of finding: the Auditor's category, or the rule of a finding from before (D81).
	const category = $derived(f.detector.replace(/^auditor:/, ''));
	const byAgent = $derived(f.detector.startsWith('auditor'));
	const open = $derived(f.status === 'new' || f.status === 'acknowledged');
	const label = 'text-xs leading-4 font-semibold text-muted-foreground';
</script>

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-6 text-sm">
	<header class="flex flex-col gap-2">
		<div class="flex min-h-6 flex-wrap items-center gap-2 text-[13px] text-muted-foreground">
			{#if byAgent}<AgentBadge role="auditor" size="sm" />{/if}
			<span>
				{#if byAgent}<span class="font-medium text-foreground">The Auditor</span> found a risk{:else}A
					check found a risk{/if}{f.repo ? ` in ${f.repo}` : ''}, <Ago at={f.firstSeen} />
			</span>
		</div>
		<h2 class="text-[1.625rem] leading-8 font-bold [overflow-wrap:anywhere]">{f.title}</h2>
		<p
			class="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] leading-5 text-muted-foreground"
		>
			<span class={cn('flex items-center gap-1.5 font-semibold', sev.text)}>
				<span class={cn('size-2 rounded-full', sev.dot)} aria-hidden="true"></span>{sev.label}
			</span>
			· {f.domain}{category !== f.domain ? ` · ${category}` : ''}{f.services.length
				? ` · ${f.services.join(', ')}`
				: ''} · last seen <Ago at={f.lastSeen} />
		</p>
	</header>

	{#if f.status === 'dismissed'}
		<p class="text-[13px] leading-5 text-muted-foreground">
			Dismissed by {f.decidedBy}: <span class="italic">{f.reason}</span>
		</p>
	{:else if f.status === 'resolved'}
		<p class="text-[13px] leading-5 text-muted-foreground">
			Resolved {#if f.resolvedAt}<Ago at={f.resolvedAt} />{/if}{f.decidedBy
				? ` by ${f.decidedBy}.`
				: `: ${f.reason || 'the check no longer sees it.'}`}
		</p>
	{/if}

	{#if j && j.status === 'pending' && open}
		<section
			aria-label="The Compactor's judgement"
			class="flex flex-col gap-3 border-l-2 border-agent-compactor pl-4"
		>
			<p class="flex items-center gap-2.5">
				<AgentBadge role="compactor" size="sm" />
				<span>
					<span class="font-semibold">Compactor:</span> probably handled in
					<span class="font-semibold">{j.evidence?.repo ?? 'a related repository'}</span>
				</span>
			</p>
			<p class="leading-6">{j.reason}</p>
			{#if j.evidence}<CodeEvidence e={j.evidence} />{/if}
			<div class="flex flex-wrap gap-2">
				<Button size="sm" disabled={busy} onclick={() => judge(true)}>
					Dismiss: handled there
				</Button>
				<Button size="sm" variant="outline" disabled={busy} onclick={() => judge(false)}>
					Still holds
				</Button>
			</div>
		</section>
	{:else if j && (j.status === 'noted' || j.status === 'kept')}
		<p class="flex items-start gap-2.5 text-[13px] leading-5 text-muted-foreground">
			<AgentBadge role="compactor" size="sm" />
			<span class="pt-1">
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
		<p class="flex items-start gap-2.5 text-[13px] leading-5 text-muted-foreground">
			<AgentBadge role="engineer" size="sm" />
			<span class="pt-1">
				{#if f.task.automatic && (f.task.runStatus === 'queued' || f.task.runStatus === 'running')}
					Zunft gave the Engineer this finding on its own, while the model had room; it's working on
					a fix.
				{:else if f.task.automatic}
					Zunft gave the Engineer this finding on its own, while the model had room.
				{:else}
					A ticket was made from it.
				{/if}
			</span>
		</p>
	{/if}

	<p class="text-base leading-7">{f.explanation}</p>
	{#if f.fix}
		<section class="flex flex-col gap-1">
			<h3 class={label}>How to fix it</h3>
			<p class="leading-6">{f.fix}</p>
		</section>
	{/if}
	{#if f.evidence.length}
		<section class="flex flex-col gap-1.5">
			<h3 class={label}>Evidence</h3>
			<ul class="flex flex-col gap-2">
				{#each f.evidence as e, i (i)}
					<li><CodeEvidence {e} /></li>
				{/each}
			</ul>
		</section>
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

	<DecisionBar>
		{#snippet note()}
			{#if dismissing}
				Say why. It stays dismissed when the Auditor reports it again, and the next audit reads the
				reason.
			{:else if !open}
				Decided. Reopening puts it back among the open findings.
			{:else if f.task}
				A case covers it. You can still decide it yourself.
			{:else}
				Open a case to have it fixed, or decide it yourself.
			{/if}
		{/snippet}
		{#if dismissing}
			<form
				class="flex flex-[1_1_100%] flex-col gap-2"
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
				<div class="flex justify-end gap-2">
					<Button type="button" variant="ghost" onclick={() => (dismissing = false)}>Cancel</Button>
					<Button type="submit" variant="destructive" disabled={busy || !reason.trim()}>
						Dismiss
					</Button>
				</div>
			</form>
		{:else if open}
			<Button variant="ghost" disabled={busy} onclick={() => (dismissing = true)}>Dismiss</Button>
			<Button variant="outline" disabled={busy} onclick={() => decide('resolved')}>Resolved</Button>
			{#if f.status === 'new'}
				<Button variant="outline" disabled={busy} onclick={() => decide('acknowledged')}>
					Acknowledge
				</Button>
			{/if}
			{#if f.task}
				<Button href={resolve('/(app)/work/tasks/[id]', { id: f.task.id })}>Open its ticket</Button>
			{:else}
				<Button disabled={busy} onclick={makeTask}>Open a case</Button>
			{/if}
		{:else}
			<Button variant="outline" disabled={busy} onclick={() => decide('new')}>Reopen</Button>
		{/if}
	</DecisionBar>
</div>
