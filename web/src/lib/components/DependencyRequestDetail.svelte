<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DiffView from '#lib/components/runs/DiffView.svelte';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import Prose from '#lib/components/Prose.svelte';
	import Section from '#lib/components/Section.svelte';
	import { agentOf } from '#lib/agents.js';
	import type { DependencyRequest } from '#lib/api/client.js';
	import { decideDependencies, fileDiff, settledText, whyWaiting } from '#lib/dependencies.js';

	// One dependency request (D99): an agent asks Zunft to run a command that installs dependencies,
	// in a sandbox with internet that holds only the files it names. The decision covers exactly
	// this command with these files; approving also approves the command for the repository, so
	// later runs with the base commit's files need no one. Agents word the same install each in
	// their own way, so a decision also settles the repository's other waiting requests it answers
	// (D120), which the view names before the decision. The decision is on the bar below.
	let { item, keys = false }: { item: DependencyRequest; keys?: boolean } = $props();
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

	// With `keys`, `a` and `r` take the decision: only where one decision is on screen.
	let reasonInput = $state<HTMLTextAreaElement | null>(null);
	function onkeydown(e: KeyboardEvent) {
		if (!keys || busy || e.metaKey || e.ctrlKey || e.altKey) return;
		const t = e.target as HTMLElement;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		if (e.key === 'a' && true) {
			e.preventDefault();
			void decide(true);
		} else if (e.key === 'r' && true) {
			e.preventDefault();
			rejecting = true;
			queueMicrotask(() => reasonInput?.focus());
		}
	}
</script>

<svelte:window {onkeydown} />

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1 text-sm">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<span class="font-medium text-foreground">
			The {agentOf(item.role).name} asks for dependencies in {item.repo}
		</span>, <Ago at={item.createdAt} />. {whyWaiting(item)}
	</p>

	<!-- The command and the files are what is approved, so they stand whole; only the agent's
	     reason is folded. -->
	<Section title="The command">
		<pre
			class="overflow-x-auto rounded-lg bg-muted px-4 py-3 font-mono text-[13px] whitespace-pre-wrap">{item.command}</pre>
	</Section>

	{#if item.reason}
		<Section title="Why the agent needs it" rule>
			<Prose text={item.reason} lines={3} />
		</Section>
	{/if}

	<Section title="The files it gets, against the base commit" rule>
		{#if unchanged.length}
			<p class="text-muted-foreground">Unchanged: {unchanged.map((c) => c.path).join(', ')}</p>
		{/if}
		{#each changed as c (c.path)}
			<div class="flex flex-col gap-1">
				<p class="font-medium">
					{c.path}
					<span class="font-normal text-muted-foreground">
						· {c.change === 'new' ? 'new file' : 'changed'}
					</span>
				</p>
				<DiffView diff={fileDiff(c.path, c.change, c.diff ?? '')} />
			</div>
		{/each}
		{#if changed.length}
			<p class="text-[13px] leading-5 text-muted-foreground">
				Read every line: some dependency files hold scripts that run during the install (such as
				<code>scripts</code> in package.json).
			</p>
		{/if}
	</Section>

	{#if item.settles.length}
		<Section title="What approving also settles in {item.repo}" rule>
			<ul class="flex flex-col gap-1">
				{#each item.settles as other (other.id)}
					<li class="leading-6">
						<code class="rounded bg-muted px-1.5 py-0.5 font-mono text-[13px]">
							{other.command}
						</code>
						<span class="text-muted-foreground">
							from the {agentOf(other.role).name}
							{settledText(other)}
						</span>
					</li>
				{/each}
			</ul>
		</Section>
	{/if}

	<p class="text-[13px] leading-5 text-muted-foreground">
		{#if engineer}
			The Engineer doesn't wait: its change pauses, and once every decision is in, a new run
			continues the task, with the dependencies if you approve, or with your reason if you reject.
		{:else}
			The agent went on without it; later runs in {item.repo} get it if you approve.
		{/if}
	</p>

	<DecisionBar>
		{#snippet note()}
			{#if rejecting}
				Say why not, if you like. The agent reads it. This command with these files is then rejected
				in {item.repo} without asking again; the repository's page lets you take that back.
			{:else}
				Approving runs exactly this command with exactly these files, in a sandbox that reaches the
				internet but holds none of the code. It also approves the command for {item.repo}.
			{/if}
		{/snippet}
		{#if rejecting}
			<form
				class="flex flex-[1_1_100%] flex-col gap-2"
				onsubmit={(e) => {
					e.preventDefault();
					void decide(false);
				}}
			>
				<Textarea
					bind:ref={reasonInput}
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
		{:else}
			<Button variant="outline" disabled={busy} onclick={() => (rejecting = true)}>
				Reject
				{#if keys}<kbd class="kbd">R</kbd>{/if}
			</Button>
			<Button disabled={busy} onclick={() => decide(true)}>
				Approve
				{#if keys}<kbd class="kbd border-white/40 bg-transparent text-primary-foreground">
						A
					</kbd>{/if}
			</Button>
		{/if}
	</DecisionBar>
</div>
