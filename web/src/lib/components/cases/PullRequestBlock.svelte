<script lang="ts">
	import { resolve } from '$app/paths';
	import Check from '@lucide/svelte/icons/check';
	import Clock from '@lucide/svelte/icons/clock';
	import GitBranch from '@lucide/svelte/icons/git-branch';
	import X from '@lucide/svelte/icons/x';
	import type { Schemas } from '#lib/api/client.js';

	// The pull request for a task's change on GitHub (step 5b): where it stands, who approved
	// it, and what CI says, as of Zunft's last look, with the end of each failed check's log. A
	// check is a check run or a commit status, which has no log, only a line and a page elsewhere
	// (D126). Zunft keeps looking while the pull request is open, so this changes when a check is
	// run again (D127).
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
		<p class="flex flex-wrap items-center gap-x-1.5">
			<Check class="size-4 text-success" />Approved by @{pr.approvedBy} on GitHub.
		</p>
	{/if}
	{#if pr.state === 'open' && pr.autoPushes > 0}
		<!-- Fixes for failing checks and rebases of a branch only Zunft pushed to go without an
		     ack, a few per pull request (D140). -->
		<p class="text-muted-foreground">
			Zunft pushed here without an ack {pr.autoPushes}
			{pr.autoPushes === 1 ? 'time' : 'times'}, of at most 3: fixes for failing checks and rebases.{pr.autoPushes >=
			3
				? ' The next push waits for an ack.'
				: ''}
		</p>
	{/if}
	{#if pr.checks}
		{@const ck = pr.checks}
		{@const sha = ck.headSha.slice(0, 8)}
		<!-- What failed before the checks were run again: a check that fails now and then. -->
		{@const before = ck.failures.map((f) => f.name).join(', ')}
		{#if ck.status === 'passed'}
			<p class="flex items-center gap-1.5 text-success">
				<Check class="size-4" />Checks passed at
				<span class="font-mono text-xs">{sha}</span>
			</p>
			{#if before}
				<p class="text-muted-foreground">{before} failed there first, and passed when run again.</p>
			{/if}
		{:else if ck.status === 'pending'}
			<!-- A commit status can stay pending for as long as it waits for people (D126). -->
			<p class="flex flex-wrap items-center gap-x-1.5">
				<Clock class="size-4 text-muted-foreground" />No check failed at
				<span class="font-mono text-xs">{sha}</span>
				<span class="text-muted-foreground">Still pending: {ck.pending.join(', ')}.</span>
			</p>
			{#if before}
				<p class="text-muted-foreground">{before} failed there first, and was run again.</p>
			{/if}
		{:else}
			<p class="flex items-center gap-1.5 text-destructive">
				<X class="size-4" />Checks failed at
				<span class="font-mono text-xs">{sha}</span>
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
				<p class="text-muted-foreground">Still pending: {ck.pending.join(', ')}.</p>
			{/if}
			{#if ck.runId}
				<p class="text-muted-foreground">
					The Engineer tries a fix on top of it;
					<a
						href={resolve('/(app)/guild/runs/[id]', { id: ck.runId })}
						class="text-primary hover:underline"
					>
						its run
					</a>. {pr.autoPushes < 3
						? 'Once it is checked and reviewed, the fix is pushed without an ack.'
						: 'Zunft made its 3 pushes without an ack here, so the fix waits in Work like any change.'}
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
	{#if pr.conflicts?.length}
		<!-- The default branch moved since; the branch can't merge until it's rebased (D133). -->
		<p class="flex flex-wrap items-center gap-x-1.5 text-warning">
			<GitBranch class="size-4" />Can’t merge into {pr.baseBranch}: it stands on {pr.conflicts.join(
				', '
			)}.
		</p>
		{#if pr.conflictRun}
			<p class="text-muted-foreground">
				The Engineer is rebasing it onto the current default branch;
				<a
					href={resolve('/(app)/guild/runs/[id]', { id: pr.conflictRun })}
					class="text-primary hover:underline"
				>
					its run
				</a>.
			</p>
		{:else}
			<p class="text-muted-foreground">A rebase onto the current default branch will follow.</p>
		{/if}
	{/if}
</div>
