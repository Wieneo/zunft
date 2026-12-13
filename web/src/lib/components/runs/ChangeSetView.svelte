<script lang="ts">
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Download from '@lucide/svelte/icons/download';
	import Copy from '@lucide/svelte/icons/copy';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import DiffView from '#lib/components/runs/DiffView.svelte';
	import QuestionAnswer from '#lib/components/runs/QuestionAnswer.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { timeAgo } from '#lib/format.js';
	import type { ChangeSet } from '#lib/api/client.js';

	// An Engineer run's result: its summary or question, Zunft's checks, the rerun tests, how to
	// try it locally, and the diff.
	// answerable: the question may be answered here (the task's latest result, nothing running).
	// asked: show the question the run ended with; off where the question is shown beside it.
	// summary: show the Engineer's summary; off where it stands above the view already.
	let {
		cs,
		answerable = false,
		asked = true,
		summary = true
	}: { cs: ChangeSet; answerable?: boolean; asked?: boolean; summary?: boolean } = $props();

	const file = $derived(`cs-${cs.id.slice(0, 8)}.bundle`);
	const fetchCommand = $derived(`git fetch ${file} ${cs.branch}:${cs.branch}`);
	const added = $derived(cs.files.reduce((n, f) => n + f.added, 0));
	const deleted = $derived(cs.files.reduce((n, f) => n + f.deleted, 0));

	async function copy(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			toast.success('Copied.');
		} catch {
			toast.error('Copying is not available here; select the command instead.');
		}
	}
</script>

<div class="flex flex-col gap-6 text-sm">
	{#if !asked}
		<!-- The question is shown by the decision above. -->
	{:else if cs.status === 'question'}
		<div class="flex flex-col gap-4 rounded-lg border border-attention/60 bg-attention/10 p-4">
			<div>
				<p class="font-medium">The Engineer needs a decision</p>
				<p class="mt-1 leading-relaxed whitespace-pre-wrap">{cs.question}</p>
			</div>
			{#if answerable}
				<QuestionAnswer changeSetId={cs.id} commits={cs.bundleSize > 0} />
			{/if}
		</div>
	{:else if cs.question}
		<div class="rounded-lg border p-4">
			<p class="font-medium">The Engineer asked</p>
			<p class="mt-1 leading-relaxed whitespace-pre-wrap">{cs.question}</p>
			{#if cs.answer}
				<p class="mt-3 font-medium">
					{cs.answeredBy || 'An engineer'} answered{cs.answeredAt
						? ` ${timeAgo(cs.answeredAt)}`
						: ''}
				</p>
				<p class="mt-1 leading-relaxed whitespace-pre-wrap">{cs.answer}</p>
			{/if}
		</div>
	{/if}

	{#if summary}
		<section class="flex flex-col gap-1">
			<h3 class="font-medium text-muted-foreground">Summary</h3>
			<p class="leading-relaxed whitespace-pre-wrap">{cs.summary}</p>
		</section>
	{/if}

	{#if cs.status === 'pending'}
		<p class="text-muted-foreground">The runner is committing, testing and uploading the change.</p>
	{:else if cs.status === 'checking'}
		<p class="text-muted-foreground">
			Zunft is checking the change: base commit, branch and secrets.
		</p>
	{:else if cs.status === 'empty'}
		<p class="text-muted-foreground">The run made no commits, so there is no change.</p>
	{:else if cs.status === 'missing'}
		<p class="text-destructive">The run ended before the runner uploaded the change.</p>
	{:else if cs.status === 'paused'}
		<p class="text-muted-foreground">
			The run asked for dependencies that wait for an engineer's decision in its case. Once every
			decision is in, a new run continues from this change.
		</p>
	{:else if cs.status === 'continued'}
		<p class="text-muted-foreground">A later run continued from here.</p>
	{:else if cs.status === 'reviewing' && !cs.qa}
		<p class="text-muted-foreground">
			The change passed its checks. QA reviews it together with the case's other changes, once every
			task of the case is implemented.
		</p>
	{:else if cs.status === 'reviewing'}
		<p class="text-muted-foreground">
			QA reviews the change before it waits for an ack. When QA asks for changes, the Engineer
			revises it first.
		</p>
	{:else if cs.status === 'revised'}
		<p class="text-muted-foreground">
			QA asked for changes; a later run revised the change from here.
		</p>
	{/if}

	{#if cs.qa?.review}
		<section class="flex flex-col gap-2">
			<h3 class="flex items-center gap-2 font-medium text-muted-foreground">
				<AgentBadge role="qa" size="sm" /> QA's review before the ack
				{#if cs.qaRounds}<span class="font-normal">
						· version {cs.qaRounds + 1}, after {cs.qaRounds}
						{cs.qaRounds === 1 ? 'revision' : 'revisions'}
					</span>{/if}
			</h3>
			<div class="rounded-lg border p-4"><ReviewView review={cs.qa.review} /></div>
		</section>
	{/if}

	{#if cs.checks.length}
		<section class="flex flex-col gap-2">
			<h3 class="font-medium text-muted-foreground">Checks</h3>
			<ul class="flex flex-col gap-1.5">
				{#each cs.checks as c (c.name)}
					<li class="flex gap-2">
						{#if c.ok}
							<Check class="mt-0.5 size-4 shrink-0 text-primary" aria-label="Passed" />
						{:else}
							<X class="mt-0.5 size-4 shrink-0 text-destructive" aria-label="Failed" />
						{/if}
						<span class="min-w-0">
							<span class="font-medium">{c.name}</span>
							{#if c.detail}<span class="text-muted-foreground"> · {c.detail}</span>{/if}
						</span>
					</li>
				{/each}
			</ul>
		</section>
	{/if}

	<!-- Only change sets from before D83: the runner no longer reruns a test command. -->
	{#if cs.testCommand}
		<section class="flex flex-col gap-2">
			<h3 class="font-medium text-muted-foreground">Tests, rerun by the runner</h3>
			<p class="flex flex-wrap items-center gap-2">
				<code class="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{cs.testCommand}</code>
				{#if cs.testExit === 0}
					<span class="text-primary">passed</span>
				{:else if cs.testExit !== null}
					<span class="text-destructive">failed, exit code {cs.testExit}</span>
				{/if}
			</p>
			{#if cs.testOutput}
				<details>
					<summary class="cursor-pointer text-muted-foreground">Output</summary>
					<pre
						class="mt-2 max-h-80 overflow-auto rounded-md border bg-muted p-3 font-mono text-xs whitespace-pre-wrap">{cs.testOutput}</pre>
				</details>
			{/if}
		</section>
	{/if}

	{#if cs.bundleSize > 0}
		<section class="flex flex-col gap-2">
			<h3 class="font-medium text-muted-foreground">Try it locally</h3>
			<p class="text-muted-foreground">
				Download the bundle ({Math.ceil(cs.bundleSize / 1024)} KB) and fetch it into your clone:
			</p>
			<a
				href={`/api/change-sets/${cs.id}/bundle`}
				download={file}
				rel="external"
				class="inline-flex items-center gap-1.5 self-start rounded-md border px-3 py-1.5 font-medium hover:bg-muted"
			>
				<Download class="size-4" />{file}
			</a>
			<div class="flex items-start gap-1 rounded-md bg-muted py-1 pr-1 pl-3">
				<code class="min-w-0 flex-1 py-1 font-mono text-xs break-all">{fetchCommand}</code>
				<Button
					variant="ghost"
					size="icon"
					class="size-7 shrink-0"
					aria-label="Copy the command"
					onclick={() => copy(fetchCommand)}
				>
					<Copy class="size-3.5" />
				</Button>
			</div>
		</section>
	{/if}

	{#if cs.files.length}
		<section class="flex flex-col gap-2">
			<h3 class="font-medium text-muted-foreground">
				{cs.files.length}
				{cs.files.length === 1 ? 'file' : 'files'} changed ·
				<span class="text-emerald-700 dark:text-emerald-400">+{added}</span>
				<span class="text-red-700 dark:text-red-400">−{deleted}</span>
				· <span class="font-mono">{cs.branch}</span>
			</h3>
			{#if cs.diff}<DiffView diff={cs.diff} />{/if}
		</section>
	{/if}

	<!-- The change's parts in related repositories (D92), acked and pushed together. -->
	{#each cs.repos as p (p.repoId)}
		<section class="flex flex-col gap-2">
			<h3 class="font-medium text-muted-foreground">
				In <span class="font-semibold text-foreground">{p.repo}</span> too:
				{p.files.length}
				{p.files.length === 1 ? 'file' : 'files'} changed ·
				<span class="text-emerald-700 dark:text-emerald-400">
					+{p.files.reduce((n, f) => n + f.added, 0)}
				</span>
				<span class="text-red-700 dark:text-red-400">
					−{p.files.reduce((n, f) => n + f.deleted, 0)}
				</span>
				· <span class="font-mono">{p.branch}</span>
			</h3>
			{#if p.diff}<DiffView diff={p.diff} />{:else}<p class="text-muted-foreground">
					{Math.ceil(p.bundleSize / 1024)} KB of commits, not checked yet.
				</p>{/if}
		</section>
	{/each}
</div>
