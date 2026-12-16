<script lang="ts">
	import { resolve } from '$app/paths';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import type { Schemas } from '#lib/api/client.js';

	// The pull request for a task's change on GitHub (step 5b): where it stands, who approved
	// it, and what CI said last, with the end of each failed check's log. A check is a check run
	// or a commit status, which has no log, only a line and a page elsewhere (D126).
	let { pr }: { pr: Schemas['PullRequest'] } = $props();

	// What CI said is about one commit: the pull request may have a newer one since.
	const movedOn = $derived(
		!!pr.checks && pr.state === 'open' && !!pr.headSha && pr.checks.headSha !== pr.headSha
	);

	const state = { open: 'Open', merged: 'Merged', closed: 'Closed' };
</script>

<div class="flex flex-col gap-2 text-sm leading-6">
	<p>
		<a
			href={pr.url}
			target="_blank"
			rel="external noopener noreferrer"
			class="font-semibold text-primary hover:underline"
		>
			#{pr.number}
			{pr.title}
		</a>
		<span class="text-muted-foreground">
			· {pr.state === 'open' && pr.draft ? 'Draft' : state[pr.state]} ·
			<span class="font-mono text-xs">{pr.headBranch}</span> into
			<span class="font-mono text-xs">{pr.baseBranch}</span>{pr.headSha
				? `, at ${pr.headSha.slice(0, 8)}`
				: ''}
		</span>
	</p>
	{#if pr.approvedBy}
		<!-- A person's approval on GitHub lets fixes for failing checks go without an ack (D98). -->
		<p class="flex flex-wrap items-center gap-x-1.5">
			<Check class="size-4 text-success" />Approved by @{pr.approvedBy} on GitHub.
			<span class="text-muted-foreground">
				Fixes for failing checks go without an ack: {pr.autoPushes} of 3 so far.
			</span>
		</p>
	{/if}
	{#if pr.checks}
		{@const ck = pr.checks}
		{#if ck.status === 'passed'}
			<p class="flex items-center gap-1.5 text-success">
				<Check class="size-4" />Checks passed at
				<span class="font-mono text-xs">{ck.headSha.slice(0, 8)}</span>
			</p>
		{:else}
			<p class="flex items-center gap-1.5 text-destructive">
				<X class="size-4" />Checks failed at
				<span class="font-mono text-xs">{ck.headSha.slice(0, 8)}</span>
			</p>
			<ul class="flex flex-col border-t border-border/60">
				{#each ck.failures as f, i (i)}
					<li class="border-b border-border/60">
						<details>
							<summary class="py-2">
								<span class="font-medium">{f.name}</span>
								<span class="text-muted-foreground">({f.conclusion.replace('_', ' ')})</span>
							</summary>
							<div class="flex flex-col gap-2 pb-3 pl-4">
								{#if f.summary}<p class="whitespace-pre-wrap">{f.summary}</p>{/if}
								{#if f.log}
									<pre
										class="rounded-md bg-muted p-3 font-mono text-xs break-words whitespace-pre-wrap">{f.log}</pre>
								{/if}
								{#if f.url}
									<a
										href={f.url}
										target="_blank"
										rel="external noopener noreferrer"
										class="text-primary hover:underline"
									>
										Open the check’s page
									</a>
								{/if}
							</div>
						</details>
					</li>
				{/each}
			</ul>
			{#if ck.pending.length}
				<!-- A commit status can stay pending for as long as it waits for people. -->
				<p class="text-muted-foreground">
					Not finished when Zunft recorded this: {ck.pending.join(', ')}.
				</p>
			{/if}
			{#if ck.runId}
				<p class="text-muted-foreground">
					The Engineer tries a fix on top of it;
					<a
						href={resolve('/(app)/guild/runs/[id]', { id: ck.runId })}
						class="text-primary hover:underline"
					>
						its run
					</a>. {pr.approvedBy && pr.autoPushes < 3
						? 'With the approval on GitHub, the fix goes without an ack.'
						: 'The fix waits in Work like any change.'}
				</p>
			{:else if ck.note}
				<p class="text-muted-foreground">{ck.note}</p>
			{/if}
		{/if}
		{#if movedOn}
			<p class="text-muted-foreground">
				The pull request has a newer commit since, whose checks aren’t done.
			</p>
		{/if}
	{/if}
</div>
