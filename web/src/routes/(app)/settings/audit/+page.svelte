<script lang="ts">
	import { createInfiniteQuery } from '@tanstack/svelte-query';
	import * as Table from '#lib/components/ui/table/index.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import { api, unwrap, type AuditEntry } from '#lib/api/client.js';
	import { formatDateTime } from '#lib/format.js';

	const audit = createInfiniteQuery(() => ({
		queryKey: ['audit'],
		initialPageParam: 0,
		queryFn: ({ pageParam }) =>
			unwrap(api.GET('/api/audit', { params: { query: { limit: 50, before: pageParam } } })),
		getNextPageParam: (last) => last.next ?? undefined
	}));

	const entries = $derived(audit.data?.pages.flatMap((p) => p.entries) ?? []);

	const kindLabel: Record<AuditEntry['actorKind'], string> = {
		user: 'Person',
		agent: 'Agent',
		system: 'Zunft'
	};
</script>

<PageHeader
	title="Audit log"
	description="All actions by users, agents and Zunft. Entries are immutable."
/>

<div class="overflow-x-auto rounded-xl border">
	<Table.Root>
		<Table.Header>
			<Table.Row>
				<Table.Head class="w-44">When</Table.Head>
				<Table.Head>Who</Table.Head>
				<Table.Head>What</Table.Head>
				<Table.Head>On</Table.Head>
			</Table.Row>
		</Table.Header>
		<Table.Body>
			{#each entries as e (e.id)}
				<Table.Row>
					<Table.Cell class="whitespace-nowrap text-muted-foreground">
						{formatDateTime(e.at)}
					</Table.Cell>
					<Table.Cell>
						<span class="flex items-center gap-2">
							<Badge variant="secondary">{kindLabel[e.actorKind]}</Badge>{e.actorName}
						</span>
					</Table.Cell>
					<Table.Cell class="font-mono text-[13px]">{e.action}</Table.Cell>
					<Table.Cell class="text-muted-foreground">{e.target || '–'}</Table.Cell>
				</Table.Row>
			{:else}
				<Table.Row>
					<Table.Cell colspan={4} class="py-10 text-center text-muted-foreground">
						{audit.isPending ? 'Loading…' : 'Nothing recorded yet.'}
					</Table.Cell>
				</Table.Row>
			{/each}
		</Table.Body>
	</Table.Root>
</div>
{#if audit.hasNextPage}
	<div class="mt-4 flex justify-center">
		<Button
			variant="outline"
			onclick={() => audit.fetchNextPage()}
			disabled={audit.isFetchingNextPage}
		>
			Load older entries
		</Button>
	</div>
{/if}
