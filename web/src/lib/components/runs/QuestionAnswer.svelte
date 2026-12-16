<script lang="ts">
	import type { Snippet } from 'svelte';
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import { answerQuestion } from '#lib/questions.js';
	import { cn } from '#lib/utils.js';

	// The answer to the Engineer's question (D100): it starts a run that continues the task from
	// where the asking run stopped, told the question and this answer. With `bar`, the button is on
	// the bar a decision is taken on, as in Work and on a case's page. What it is given as
	// children stands between the answer and the button: the field comes right after the question,
	// and what else there is to read (where the run got to) follows it.
	let {
		changeSetId,
		commits = true,
		bar = false,
		children
	}: { changeSetId: string; commits?: boolean; bar?: boolean; children?: Snippet } = $props();
	const qc = useQueryClient();
	let answer = $state('');
	let busy = $state(false);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		if (await answerQuestion(qc, changeSetId, answer)) answer = '';
		busy = false;
	}
</script>

{#snippet how()}
	A new run continues the task {commits
		? 'from the commits this run made'
		: 'from the task’s base'}, with your answer.
{/snippet}

<form class={cn('flex flex-col gap-2', bar && 'flex-1')} onsubmit={submit}>
	<label class={bar ? 'text-sm leading-5 font-semibold' : 'font-medium'} for="answer-{changeSetId}">
		Your answer
	</label>
	<Textarea
		id="answer-{changeSetId}"
		bind:value={answer}
		rows={4}
		maxlength={4000}
		required
		placeholder="What the Engineer should do, e.g. Keep the old endpoint and mark it deprecated."
	/>
	{@render children?.()}
	{#if bar}
		<DecisionBar note={how}>
			<Button type="submit" disabled={busy || !answer.trim()}>Answer and continue</Button>
		</DecisionBar>
	{:else}
		<div class="flex flex-wrap items-center justify-between gap-2">
			<p class="text-xs text-muted-foreground">{@render how()}</p>
			<Button type="submit" disabled={busy || !answer.trim()}>Answer and continue</Button>
		</div>
	{/if}
</form>
