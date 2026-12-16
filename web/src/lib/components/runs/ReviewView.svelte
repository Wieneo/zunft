<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import Prose from '#lib/components/Prose.svelte';
	import Verdict from '#lib/components/runs/Verdict.svelte';
	import type { Review, ReviewComment } from '#lib/api/client.js';
	import { parts, restWords, tally } from '#lib/reviews.js';
	import { formatDateTime } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// QA's review, read the way a person decides on it: the verdict and how many comments there
	// are of each kind, the summary, then the comments as lines, gravest first. Blockers and
	// majors show at once; minor comments, nits and missing tests wait behind one press, so a
	// review of fifteen comments doesn't bury the two that matter.
	// draft: say that it is a draft to check and copy. Off where the decision beside it says
	// what happens to the review: one about to be posted on GitHub, QA's review before an ack.
	let { review, draft = true }: { review: Review; draft?: boolean } = $props();

	const counts = $derived(tally(review.comments));
	const split = $derived(parts(review));
	const folds = $derived(split.rest.length > 0 || split.testsFold);
	let all = $state(false);

	const verdictText: Record<string, string> = {
		approve: 'approve',
		comment: 'comment',
		request_changes: 'request changes'
	};

	function markdown(): string {
		const lines = [
			`**Review: ${verdictText[review.verdict] ?? review.verdict}**`,
			'',
			review.summary
		];
		if (review.comments.length) {
			lines.push('');
			for (const c of review.comments)
				lines.push(`- \`${c.path}:${c.line}\` (${c.severity}): ${c.body}`);
		}
		if (review.missingTests.length) {
			lines.push('', '**Missing tests**', ...review.missingTests.map((t) => `- ${t}`));
		}
		return lines.join('\n');
	}

	async function copy() {
		try {
			await navigator.clipboard.writeText(markdown());
			toast.success('Copied as Markdown.');
		} catch {
			toast.error('Copy failed.');
		}
	}

	const countTone: Record<string, string> = {
		blocker: 'font-semibold text-destructive',
		major: 'font-semibold text-warning'
	};
	const chip: Record<string, string> = {
		blocker: 'bg-destructive text-white',
		major: 'text-warning shadow-[inset_0_0_0_1px_var(--warning)]'
	};
</script>

{#snippet row(c: ReviewComment)}
	<li class="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 border-b border-border/60 py-2.5">
		<span
			class={cn(
				'mt-px self-start justify-self-start rounded-full px-2 text-xs leading-5 font-semibold',
				chip[c.severity] ?? 'bg-muted text-muted-foreground'
			)}
		>
			{c.severity}
		</span>
		<div class="flex min-w-0 flex-col gap-0.5">
			<span class="font-mono text-xs leading-5 [overflow-wrap:anywhere] text-muted-foreground">
				{c.path}:{c.line}
			</span>
			<Prose text={c.body} lines={5} class="max-w-[41rem]" />
		</div>
	</li>
{/snippet}

<div class="flex flex-col gap-3 text-sm">
	<div class="flex flex-wrap items-center gap-x-3 gap-y-1.5">
		<Verdict verdict={review.verdict} />
		<span class="text-[13px] leading-5 text-muted-foreground">
			{#each counts as t, i (t.severity)}
				{i ? ' · ' : ''}<span class={countTone[t.severity]}>{t.words}</span>
			{:else}
				No comments on lines
			{/each}
			{#if review.missingTests.length}
				· {review.missingTests.length} missing {review.missingTests.length === 1 ? 'test' : 'tests'}
			{/if}
		</span>
		<span class="flex-1"></span>
		<Button variant="outline" size="sm" onclick={copy}>Copy as Markdown</Button>
	</div>

	<Prose text={review.summary} lines={4} />

	{#if review.comments.length || review.missingTests.length}
		<ul class="flex flex-col border-t border-border/60">
			{#each split.first as c, i (i)}
				{@render row(c)}
			{/each}
			{#if all}
				{#each split.rest as c, i (i)}
					{@render row(c)}
				{/each}
			{/if}
			{#if review.missingTests.length && (all || !split.testsFold)}
				<li class="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 border-b border-border/60 py-2.5">
					<span class="text-xs leading-5 font-semibold text-muted-foreground">Missing tests</span>
					<ul class="flex min-w-0 flex-col gap-1">
						{#each review.missingTests as t, i (i)}
							<li><Prose text={t} class="max-w-[41rem]" /></li>
						{/each}
					</ul>
				</li>
			{/if}
		</ul>
	{/if}

	{#if folds}
		<button
			type="button"
			class="self-start text-[13px] leading-5 font-medium text-primary hover:underline"
			aria-expanded={all}
			onclick={() => (all = !all)}
		>
			{all
				? 'Show less'
				: `Show the whole review · ${restWords(split.rest, split.testsFold ? review.missingTests.length : 0)}`}
		</button>
	{/if}

	<p class="max-w-[46rem] text-[13px] leading-5 text-muted-foreground">
		Drafted <time datetime={review.createdAt}>{formatDateTime(review.createdAt)}</time>.
		{#if draft}
			A draft for you to check. For a pull request on GitHub, it waits in Work, where you can change
			it before Zunft posts it; otherwise copy it.
		{/if}
	</p>
</div>
