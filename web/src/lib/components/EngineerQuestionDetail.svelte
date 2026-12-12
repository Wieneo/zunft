<script lang="ts">
	import { resolve } from '$app/paths';
	import QuestionAnswer from '#lib/components/runs/QuestionAnswer.svelte';
	import type { EngineerQuestion } from '#lib/api/client.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';

	// A question an Engineer run ended with (D100): the run's commits are kept, and answering
	// starts a run that continues the task from them.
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
	<section class="flex flex-col gap-1">
		<h3 class="text-xs leading-4 font-semibold text-muted-foreground">The question</h3>
		<p class="text-base leading-7 font-medium whitespace-pre-wrap">{item.question}</p>
	</section>
	<section class="flex flex-col gap-1">
		<h3 class="text-xs leading-4 font-semibold text-muted-foreground">Where the run got to</h3>
		<p class="leading-6 whitespace-pre-wrap">{item.summary}</p>
	</section>
	<QuestionAnswer changeSetId={item.changeSetId} commits={item.commits} bar />
</div>
