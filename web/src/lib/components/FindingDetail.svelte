<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import CodeEvidence from '#lib/components/CodeEvidence.svelte';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import HintButton from '#lib/components/HintButton.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import Markdown from '#lib/components/Markdown.svelte';
	import Section from '#lib/components/Section.svelte';
	import { api, unwrap, type Finding } from '#lib/api/client.js';
	import { findingChoices, findingDoes, type FindingChoice } from '#lib/findings.js';
	import { openNewCase } from '#lib/new-case.svelte.js';
	import { cn } from '#lib/utils.js';

	// A finding with its decisions (D81, D109): engineers open a case for it, set it aside for
	// now, call it resolved or dismiss it. Each of the last three is taken with a note (why not
	// now, how it was fixed, why it is no problem). What a choice does is said twice: in a hint
	// at its button, and above the note while that is written. It opens like a case does: a line
	// above the title, the title, then where it stands.
	let { finding: f }: { finding: Finding } = $props();

	const qc = useQueryClient();
	// The choice being made, and its note.
	let choosing = $state<FindingChoice | null>(null);
	let why = $state('');
	let noteInput = $state<HTMLTextAreaElement | null>(null);
	let busy = $state(false);
	const choice = $derived(choosing ? findingChoices[choosing] : null);

	function choose(c: FindingChoice) {
		choosing = c;
		why = '';
		queueMicrotask(() => noteInput?.focus());
	}

	async function decide(status: Finding['status'], text = '', done = 'Reopened.') {
		busy = true;
		try {
			await unwrap(
				api.POST('/api/findings/{id}/status', {
					params: { path: { id: f.id } },
					body: { status, reason: text }
				})
			);
			choosing = null;
			why = '';
			void qc.invalidateQueries({ queryKey: ['findings'] });
			toast.success(done);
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
		openNewCase({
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
			Resolved {#if f.resolvedAt}<Ago at={f.resolvedAt} />{/if}
			{#if f.decidedBy}
				by {f.decidedBy}{#if f.reason}: <span class="italic">{f.reason}</span>{:else}.{/if}
			{:else}
				: {f.reason || 'the check no longer sees it.'}
			{/if}
		</p>
	{:else if f.status === 'acknowledged' && f.reason}
		<!-- Set aside with a note; one a case took on has none. -->
		<p class="text-[13px] leading-5 text-muted-foreground">
			Not for now, said {f.decidedBy || 'an engineer'}: <span class="italic">{f.reason}</span>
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
			<Markdown text={j.reason} dense class="max-w-[46rem]" />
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
					A task was made from it.
				{/if}
			</span>
		</p>
	{/if}

	<!-- The finding is what this pane is about, so its text stands whole, in lines one can read. -->
	<Markdown text={f.explanation} class="max-w-[46rem]" />
	{#if f.fix}
		<Section title="How to fix it" rule>
			<Markdown text={f.fix} dense class="max-w-[46rem]" />
		</Section>
	{/if}
	{#if f.evidence.length}
		<Section title="Evidence" rule>
			<ul class="flex flex-col gap-2">
				{#each f.evidence as e, i (i)}
					<li><CodeEvidence {e} /></li>
				{/each}
			</ul>
		</Section>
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
			{#if choice}
				{choice.does}
			{:else if !open}
				Decided. Reopening puts it back among the new findings.
			{:else if f.task}
				A case covers it. You can still decide it yourself.
			{:else if f.status === 'acknowledged'}
				Set aside for now. Open a case to have it fixed, or decide it.
			{:else}
				Open a case to have it fixed, or decide it yourself.
			{/if}
		{/snippet}
		{#if choosing && choice}
			<form
				class="flex flex-[1_1_100%] flex-col gap-2"
				onsubmit={(e) => {
					e.preventDefault();
					void decide(choice.status, why, choice.done);
				}}
			>
				<Textarea
					bind:ref={noteInput}
					bind:value={why}
					required={choice.required}
					maxlength={1000}
					rows={2}
					aria-label={choice.ask}
					placeholder="{choice.ask} {choice.example}"
				/>
				<div class="flex justify-end gap-2">
					<Button type="button" variant="ghost" onclick={() => (choosing = null)}>Cancel</Button>
					<Button
						type="submit"
						variant={choosing === 'dismissed' ? 'destructive' : 'default'}
						disabled={busy || (choice.required && !why.trim())}
					>
						{choice.submit}
					</Button>
				</div>
			</form>
		{:else if open}
			<HintButton
				variant="ghost"
				disabled={busy}
				hint={findingChoices.dismissed.does}
				onclick={() => choose('dismissed')}
			>
				{findingChoices.dismissed.label}
			</HintButton>
			<HintButton
				variant="outline"
				disabled={busy}
				hint={findingChoices.resolved.does}
				onclick={() => choose('resolved')}
			>
				{findingChoices.resolved.label}
			</HintButton>
			{#if f.status === 'new'}
				<HintButton
					variant="outline"
					disabled={busy}
					hint={findingChoices.later.does}
					onclick={() => choose('later')}
				>
					{findingChoices.later.label}
				</HintButton>
			{:else if !f.task}
				<!-- Set aside before: it can go back among the new ones. -->
				<HintButton
					variant="outline"
					disabled={busy}
					hint={findingDoes.reopen}
					onclick={() => decide('new')}
				>
					Back to new
				</HintButton>
			{/if}
			{#if f.task}
				<Button href={resolve('/(app)/work/tasks/[id]', { id: f.task.id })}>Open its task</Button>
			{:else}
				<HintButton disabled={busy} hint={findingDoes.case} onclick={makeTask}>
					Open a case
				</HintButton>
			{/if}
		{:else}
			<HintButton
				variant="outline"
				disabled={busy}
				hint={findingDoes.reopen}
				onclick={() => decide('new')}
			>
				Reopen
			</HintButton>
		{/if}
	</DecisionBar>
</div>
