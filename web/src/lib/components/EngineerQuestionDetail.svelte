<script lang="ts">
	import { resolve } from '$app/paths';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import QuestionAnswer from '#lib/components/runs/QuestionAnswer.svelte';
	import type { EngineerQuestion } from '#lib/api/client.js';
	import { timeAgo } from '#lib/format.js';

	// A question an Engineer run ended with (D100): the run's commits are kept, and answering
	// starts a run that continues the task from them.
	let { item }: { item: EngineerQuestion } = $props();
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-4 backdrop-blur">
	<div class="flex flex-col gap-1">
		<span class="flex flex-wrap items-center gap-2">
			<AgentBadge role="engineer" size="sm" />
			<Badge class="bg-attention text-attention-foreground">Waits for your answer</Badge>
			<span class="text-sm text-muted-foreground">
				{item.repo} · asked {timeAgo(item.createdAt)}
			</span>
		</span>
		<a
			href={resolve('/(app)/work/tasks/[id]', { id: item.workItemId })}
			class="font-semibold text-primary hover:underline"
		>
			{item.title}
		</a>
	</div>
</header>

<div class="flex flex-col gap-5 px-6 py-5 text-sm">
	<div>
		<h3 class="mb-1.5 font-medium text-muted-foreground">The question</h3>
		<p
			class="rounded-lg border bg-muted/40 px-4 py-3 text-[15px] leading-relaxed whitespace-pre-wrap"
		>
			{item.question}
		</p>
	</div>
	<div>
		<h3 class="mb-1.5 font-medium text-muted-foreground">Where the run got to</h3>
		<p class="leading-relaxed whitespace-pre-wrap">{item.summary}</p>
	</div>
	<QuestionAnswer changeSetId={item.changeSetId} commits={item.commits} />
</div>
