<script lang="ts">
	import { resolve } from '$app/paths';
	import Markdown from '#lib/components/Markdown.svelte';
	import Prose from '#lib/components/Prose.svelte';
	import Section from '#lib/components/Section.svelte';
	import QuestionAnswer from '#lib/components/runs/QuestionAnswer.svelte';
	import type { EngineerQuestion } from '#lib/api/client.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';

	// A question an Engineer run ended with (D100): the run's commits are kept, and answering
	// starts a run that continues the task from them. The answer's field comes right after the
	// question, so a long account of where the run got to doesn't stand between the two.
	let { item }: { item: EngineerQuestion } = $props();
</script>

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1 text-sm">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<a
			href={resolve('/(app)/work/tasks/[id]', { id: item.workItemId })}
			class="font-medium text-foreground hover:underline"
		>
			{item.title}
		</a>
		· {item.repo} · the Engineer asked
		<time datetime={item.createdAt} title={formatDateTime(item.createdAt)}>
			{timeAgo(item.createdAt)}
		</time>
	</p>
	<Section title="The question">
		<Markdown text={item.question} class="max-w-[46rem] font-medium" />
	</Section>
	<QuestionAnswer changeSetId={item.changeSetId} commits={item.commits} bar>
		<Section title="Where the run got to" rule class="mt-3">
			<Prose text={item.summary} lines={4} />
		</Section>
	</QuestionAnswer>
</div>
