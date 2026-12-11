<script lang="ts">
	import type { Finding } from '#lib/api/client.js';
	import { cn } from '#lib/utils.js';

	// One piece of evidence: the file and line, and the code around it as Zunft read it at the
	// commit, the line itself highlighted.
	let { e }: { e: Finding['evidence'][number] } = $props();
</script>

<div class="overflow-hidden rounded-xl border bg-card">
	<div
		class="flex flex-wrap items-baseline justify-between gap-x-3 bg-muted px-3 py-1.5 font-mono text-xs"
	>
		<span class="text-foreground">
			{e.path ? `${e.path}${e.line ? `:${e.line}` : ''}` : e.label}
		</span>
		{#if e.commit}<span class="text-muted-foreground">{e.repo} @ {e.commit.slice(0, 8)}</span>{/if}
	</div>
	{#if e.snippet}
		<div class="overflow-x-auto">
			<table class="w-full font-mono text-[13px] leading-relaxed">
				<tbody>
					{#each e.snippet.split('\n') as text, j (j)}
						{@const n = (e.snippetStart ?? 1) + j}
						<tr class={n === e.line ? 'bg-attention-soft' : ''}>
							<td
								class="w-1 pr-3 pl-3 text-right text-muted-foreground tabular-nums select-none"
								aria-hidden={n !== e.line}
							>
								{n}
							</td>
							<td
								class={cn('pr-3 whitespace-pre', n === e.line && 'font-semibold text-foreground')}
							>
								{text}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{:else if e.label && e.path && e.label !== `${e.path}:${e.line}`}
		<p class="px-3 py-2">{e.label}</p>
	{/if}
</div>
