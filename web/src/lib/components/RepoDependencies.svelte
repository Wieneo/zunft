<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Ago from '#lib/components/Ago.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { repoDependenciesQuery } from '#lib/queries.js';

	// What holds for a repository's dependency requests without asking anyone (D120): the commands
	// approved for it, the deployment's for every repository, and the rejections that answer the
	// same request again. An engineer takes the repository's own back here (D123): until then an
	// approval and a rejection held for good.
	let { id, name }: { id: string; name: string } = $props();
	const qc = useQueryClient();
	const decisions = createQuery(() => repoDependenciesQuery(id));
	const commands = $derived(decisions.data?.commands ?? []);
	const everywhere = $derived(decisions.data?.everywhere ?? []);
	const rejections = $derived(decisions.data?.rejections ?? []);
	let busy = $state(false);

	// Runs a take-back and shows what holds afterwards, which the call returns.
	async function takeBack(call: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			qc.setQueryData(['repo-dependencies', id], await call());
			void qc.invalidateQueries({ queryKey: ['dependency-requests'] });
			toast.success(done);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
	const remove = (command: string) =>
		takeBack(
			() =>
				unwrap(
					api.POST('/api/repos/{id}/dependencies/remove-command', {
						params: { path: { id } },
						body: { command }
					})
				),
			'Removed. Asked for again, the command waits for an engineer.'
		);
	const forget = (request: string) =>
		takeBack(
			() =>
				unwrap(
					api.POST('/api/dependency-requests/{id}/forget', { params: { path: { id: request } } })
				),
			'Forgotten. The next such request waits for an engineer.'
		);
	const code = 'rounded bg-muted px-1.5 py-0.5 font-mono text-xs break-all';
	const heading = 'mb-1.5 font-medium text-muted-foreground';
</script>

<Card.Root id="dependencies" class="scroll-mt-4">
	<Card.Header>
		<Card.Title>Dependencies</Card.Title>
		<Card.Description>
			Agents ask Zunft to run a command that installs dependencies. What needs no engineer in
			{name}, as long as the files the command reads are unchanged, and what was rejected for good.
		</Card.Description>
	</Card.Header>
	<Card.Content class="flex flex-col gap-4 text-sm">
		<div>
			<h3 class={heading}>Approved here</h3>
			<ul class="flex flex-col gap-2">
				{#each commands as c (c.command)}
					<li class="flex items-start justify-between gap-2">
						<div class="min-w-0">
							<code class={code}>{c.command}</code>
							<p class="mt-0.5 text-xs text-muted-foreground">
								{c.approvedBy || 'An engineer'}, <Ago at={c.approvedAt} />{c.paths.length
									? `, with ${c.paths.join(', ')}`
									: ''}
							</p>
						</div>
						<Button
							size="sm"
							variant="ghost"
							disabled={busy}
							title="Take the approval back: asked for again, the command waits for an engineer"
							onclick={() => remove(c.command)}
						>
							Remove
						</Button>
					</li>
				{:else}
					<li class="text-muted-foreground">
						{decisions.isPending ? 'Loading…' : 'No command yet.'}
					</li>
				{/each}
			</ul>
		</div>

		{#if everywhere.length}
			<div>
				<h3 class={heading}>Approved in every repository</h3>
				<ul class="flex flex-col gap-1.5">
					{#each everywhere as c (c)}
						<li><code class={code}>{c}</code></li>
					{/each}
				</ul>
				<p class="mt-1.5 text-xs text-muted-foreground">
					Set for the deployment (<span class="font-mono">ZUNFT_DEPENDENCY_COMMANDS</span>).
				</p>
			</div>
		{/if}

		{#if rejections.length}
			<div>
				<h3 class={heading}>Rejected</h3>
				<ul class="flex flex-col gap-2">
					{#each rejections as r (r.id)}
						<li class="flex items-start justify-between gap-2">
							<div class="min-w-0">
								<code class={code}>{r.command}</code>
								<p class="mt-0.5 text-xs text-muted-foreground">
									{r.rejectedBy || 'An engineer'}{#if r.rejectedAt}, <Ago at={r.rejectedAt} />{/if},
									with {r.paths.join(', ')} as they were then{r.reason ? `: ${r.reason}` : ''}
								</p>
							</div>
							<Button
								size="sm"
								variant="ghost"
								disabled={busy}
								title="Take the rejection back: the next such request waits for an engineer"
								onclick={() => forget(r.id)}
							>
								Forget
							</Button>
						</li>
					{/each}
				</ul>
				<p class="mt-1.5 text-xs text-muted-foreground">
					Agents that ask for one of these again get the reason at once, without asking you.
				</p>
			</div>
		{/if}
	</Card.Content>
</Card.Root>
