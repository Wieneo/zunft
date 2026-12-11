<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { answerQuestion } from '#lib/questions.js';

	// The answer to the Engineer's question (D100): it starts a run that continues the task from
	// where the asking run stopped, told the question and this answer.
	let { changeSetId, commits = true }: { changeSetId: string; commits?: boolean } = $props();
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

<form class="flex flex-col gap-2" onsubmit={submit}>
	<label class="font-medium" for="answer-{changeSetId}">Your answer</label>
	<Textarea
		id="answer-{changeSetId}"
		bind:value={answer}
		rows={4}
		maxlength={4000}
		required
		placeholder="What the Engineer should do, e.g. Keep the old endpoint and mark it deprecated."
	/>
	<div class="flex flex-wrap items-center justify-between gap-2">
		<p class="text-xs text-muted-foreground">
			A new run continues the task {commits
				? 'from the commits this run made'
				: 'from the ticket’s base'}, with your answer.
		</p>
		<Button type="submit" disabled={busy || !answer.trim()}>Answer and continue</Button>
	</div>
</form>
