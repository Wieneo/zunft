<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Verdict from '#lib/components/runs/Verdict.svelte';
	import type { Review, ReviewComment } from '#lib/api/client.js';
	import { formatDateTime } from '#lib/format.js';

	// posted: shown where it's about to be posted on GitHub, so the note about copying it is left out.
	let { review, posted = false }: { review: Review; posted?: boolean } = $props();

	// Comments by file, keeping the agent's order (most important first) within each file.
	const byFile = $derived.by(() => {
		const files: { path: string; comments: ReviewComment[] }[] = [];
		for (const c of review.comments) {
			let f = files.find((f) => f.path === c.path);
			if (!f) files.push((f = { path: c.path, comments: [] }));
			f.comments.push(c);
		}
		return files;
	});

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

	const severityClass: Record<string, string> = {
		blocker: 'border-destructive text-destructive',
		major: 'border-warning text-warning',
		minor: 'text-muted-foreground',
		nit: 'text-muted-foreground'
	};
</script>

<div class="flex flex-col gap-5">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div class="flex items-center gap-3">
			<Verdict verdict={review.verdict} />
			<span class="text-sm text-muted-foreground">Drafted {formatDateTime(review.createdAt)}</span>
		</div>
		<Button variant="outline" size="sm" onclick={copy}>Copy as Markdown</Button>
	</div>

	<p class="leading-relaxed whitespace-pre-wrap">{review.summary}</p>

	{#if byFile.length}
		<div class="flex flex-col gap-4">
			{#each byFile as f (f.path)}
				<section class="overflow-hidden rounded-lg border">
					<h3 class="border-b bg-muted px-4 py-2 font-mono text-sm">{f.path}</h3>
					<ul class="divide-y">
						{#each f.comments as c, i (i)}
							<li class="flex flex-col gap-1.5 px-4 py-3">
								<span class="flex items-center gap-2 text-sm">
									<span class="font-mono text-muted-foreground">line {c.line}</span>
									<Badge variant="outline" class={severityClass[c.severity]}>{c.severity}</Badge>
								</span>
								<p class="leading-relaxed whitespace-pre-wrap">{c.body}</p>
							</li>
						{/each}
					</ul>
				</section>
			{/each}
		</div>
	{:else}
		<p class="text-sm text-muted-foreground">No inline comments.</p>
	{/if}

	{#if review.missingTests.length}
		<section class="flex flex-col gap-2">
			<h3 class="text-sm font-medium">Missing tests</h3>
			<ul class="list-disc pl-5 text-sm leading-relaxed">
				{#each review.missingTests as t, i (i)}
					<li>{t}</li>
				{/each}
			</ul>
		</section>
	{/if}

	{#if !posted}
		<p class="text-sm text-muted-foreground">
			A draft for you to check. For a pull request on GitHub, it waits in the Inbox, where you can
			change it before Zunft posts it; otherwise copy it.
		</p>
	{/if}
</div>
