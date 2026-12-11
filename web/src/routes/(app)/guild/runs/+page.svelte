<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import * as Table from '#lib/components/ui/table/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import RunStatus from '#lib/components/runs/RunStatus.svelte';
	import { runsQuery } from '#lib/queries.js';
	import { formatDuration, timeAgo } from '#lib/format.js';

	const runs = createQuery(() => runsQuery());
	const roles: Record<string, string> = {
		qa: 'QA',
		engineer: 'Engineer',
		indexer: 'Indexer',
		auditor: 'Auditor'
	};
</script>

<PageHeader
	title="Runs"
	description="Every agent run: what it worked on, how long it took, how many tokens it used. Each run keeps its transcript."
/>

<div class="overflow-x-auto rounded-xl border">
	<Table.Root>
		<Table.Header>
			<Table.Row>
				<Table.Head>Run</Table.Head>
				<Table.Head>Repository</Table.Head>
				<Table.Head>Status</Table.Head>
				<Table.Head>Started</Table.Head>
				<Table.Head class="text-right">Took</Table.Head>
				<Table.Head class="text-right">Tokens</Table.Head>
			</Table.Row>
		</Table.Header>
		<Table.Body>
			{#each runs.data ?? [] as r (r.id)}
				<Table.Row>
					<Table.Cell>
						<a
							href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
							class="font-medium hover:underline"
						>
							{roles[r.role] ?? r.role}{r.reviewRequestTitle || r.workItemTitle
								? `: ${r.reviewRequestTitle || r.workItemTitle}`
								: ''}
						</a>
						{#if r.task}
							<span class="block text-xs text-muted-foreground">{r.task}</span>
						{/if}
					</Table.Cell>
					<Table.Cell class="font-mono text-sm">{r.repo}</Table.Cell>
					<Table.Cell><RunStatus status={r.status} /></Table.Cell>
					<Table.Cell class="whitespace-nowrap text-muted-foreground">
						{timeAgo(r.createdAt)}
					</Table.Cell>
					<Table.Cell class="text-right whitespace-nowrap tabular-nums">
						{r.startedAt ? formatDuration(r.startedAt, r.finishedAt) : '–'}
					</Table.Cell>
					<Table.Cell class="text-right tabular-nums">
						{r.tokensUsed.toLocaleString('en')}
					</Table.Cell>
				</Table.Row>
			{:else}
				<Table.Row>
					<Table.Cell colspan={6} class="py-10 text-center text-muted-foreground">
						{runs.isPending ? 'Loading…' : 'No runs yet. Give the guild a task with New task.'}
					</Table.Cell>
				</Table.Row>
			{/each}
		</Table.Body>
	</Table.Root>
</div>
