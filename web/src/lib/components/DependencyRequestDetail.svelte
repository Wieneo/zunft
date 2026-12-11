<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DiffView from '#lib/components/runs/DiffView.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import type { DependencyRequest } from '#lib/api/client.js';
	import { decideDependencies, fileDiff, whyWaiting } from '#lib/dependencies.js';
	import { timeAgo } from '#lib/format.js';

	// One dependency request (D99): an agent asks Zunft to run a command that installs dependencies,
	// in a sandbox with internet that holds only the files it names. The decision covers exactly
	// this command with these files; approving also approves the command for the repository, so
	// later runs with the base commit's files need no one.
	let { item }: { item: DependencyRequest } = $props();
	const qc = useQueryClient();
	let busy = $state(false);
	let rejecting = $state(false);
	let reason = $state('');

	const changed = $derived(item.changes.filter((c) => c.change !== 'unchanged'));
	const unchanged = $derived(item.changes.filter((c) => c.change === 'unchanged'));
	const engineer = $derived(item.role === 'engineer' && !!item.workItemId);

	async function decide(approve: boolean) {
		busy = true;
		if (await decideDependencies(qc, item, approve, approve ? '' : reason)) {
			rejecting = false;
			reason = '';
		}
		busy = false;
	}
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-4 backdrop-blur">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div class="flex min-w-0 flex-col gap-1">
			<span class="flex flex-wrap items-center gap-2">
				<AgentBadge role={item.role} size="sm" />
				<Badge class="bg-attention text-attention-foreground">
					Waits for you
				</Badge>
				<span class="text-sm text-muted-foreground">
					{item.repo} · asked {timeAgo(item.createdAt)}
				</span>
			</span>
			<p class="text-sm text-muted-foreground">{whyWaiting(item)}</p>
		</div>
		<div class="flex shrink-0 flex-wrap gap-2">
			<Button variant="outline" disabled={busy} onclick={() => (rejecting = !rejecting)}>
				Reject
			</Button>
			<Button disabled={busy} onclick={() => decide(true)}>Approve</Button>
		</div>
	</div>
	{#if rejecting}
		<form
			class="mt-3 flex flex-col gap-2"
			onsubmit={(e) => {
				e.preventDefault();
				void decide(false);
			}}
		>
			<Textarea
				bind:value={reason}
				rows={2}
				maxlength={2000}
				aria-label="Reason"
				placeholder="Why not? The agent reads it, e.g. Use the standard library's sort instead."
			/>
			<div class="flex justify-end gap-2">
				<Button type="button" variant="ghost" onclick={() => (rejecting = false)}>Cancel</Button>
				<Button type="submit" variant="destructive" disabled={busy}>Reject</Button>
			</div>
		</form>
	{/if}
</header>

<div class="flex flex-col gap-5 px-6 py-5 text-sm">
	<div>
		<h3 class="mb-1.5 font-medium text-muted-foreground">The command</h3>
		<pre
			class="overflow-x-auto rounded-lg border bg-muted/40 px-4 py-3 font-mono text-[13px] whitespace-pre-wrap">{item.command}</pre>
	</div>

	{#if item.reason}
		<div>
			<h3 class="mb-1.5 font-medium text-muted-foreground">Why the agent needs it</h3>
			<p class="leading-relaxed whitespace-pre-wrap">{item.reason}</p>
		</div>
	{/if}

	<div>
		<h3 class="mb-1.5 font-medium text-muted-foreground">
			The files it gets, against the base commit
		</h3>
		{#if unchanged.length}
			<p class="mb-2 text-muted-foreground">
				Unchanged: {unchanged.map((c) => c.path).join(', ')}
			</p>
		{/if}
		{#each changed as c (c.path)}
			<div class="mb-3">
				<p class="mb-1 font-medium">
					{c.path}
					<span class="font-normal text-muted-foreground">
						· {c.change === 'new' ? 'new file' : 'changed'}
					</span>
				</p>
				<DiffView diff={fileDiff(c.path, c.change, c.diff ?? '')} />
			</div>
		{/each}
		{#if changed.length}
			<p class="text-muted-foreground">
				Read every line: some dependency files hold scripts that run during the install (such as
				<code>scripts</code> in package.json).
			</p>
		{/if}
	</div>

	<div class="rounded-md bg-muted px-3 py-2 leading-relaxed">
		<p>
			Approving runs exactly this command, with exactly these files, in a sandbox that reaches the
			internet but holds none of the code, and puts what it writes into the agent's sandbox. It also
			approves the command for {item.repo}: asked for again with the base commit's files, it goes
			through without anyone.
		</p>
		{#if engineer}
			<p class="mt-2">
				The Engineer doesn't wait: its change pauses, and once every decision is in, a new run
				continues the task, with the dependencies if you approve, or with your reason if you reject.
			</p>
		{:else}
			<p class="mt-2">
				The agent went on without it; later runs in {item.repo} get it if you approve.
			</p>
		{/if}
	</div>
</div>
