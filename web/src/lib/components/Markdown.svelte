<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { blocks, type Block, type Span } from '#lib/markdown.js';
	import { cn } from '#lib/utils.js';

	// Text a model wrote, as it means it: paragraphs, lists, tables, code. It is rendered from
	// blocks and spans (markdown.ts), never as HTML, so nothing in it can run in the page.
	// `dense` sets it in the size of the text around a decision, with headings no larger than
	// the text: a chat's answer is a document, a summary in a case is a few lines among others.
	let {
		text,
		dense = false,
		class: className = ''
	}: { text: string; dense?: boolean; class?: string } = $props();

	const lh = $derived(dense ? 'leading-6' : 'leading-7');

	const parsed = $derived(blocks(text));

	async function copy(code: string) {
		try {
			await navigator.clipboard.writeText(code);
			toast.success('Copied to clipboard.');
		} catch {
			toast.error('Copy failed. Select the text manually.');
		}
	}
</script>

{#snippet line(spans: Span[])}
	{#each spans as s, i (i)}
		{#if s.type === 'text'}
			{s.text}
		{:else if s.type === 'code'}
			<code class="rounded bg-muted px-1 py-0.5 font-mono text-[0.86em] [overflow-wrap:anywhere]">
				{s.text}
			</code>
		{:else if s.type === 'strong'}
			<strong class="font-semibold">{@render line(s.spans)}</strong>
		{:else if s.type === 'em'}
			<em>{@render line(s.spans)}</em>
		{:else if s.href.startsWith('/')}
			<!-- A place in Zunft that the model named, or a web address: not routes the app can check. -->
			<!-- eslint-disable svelte/no-navigation-without-resolve -->
			<a href={s.href} class="font-medium text-primary hover:underline">{@render line(s.spans)}</a>
		{:else}
			<a
				href={s.href}
				target="_blank"
				rel="noreferrer noopener"
				class="font-medium [overflow-wrap:anywhere] text-primary hover:underline"
			>
				{@render line(s.spans)}
			</a>
			<!-- eslint-enable svelte/no-navigation-without-resolve -->
		{/if}
	{/each}
{/snippet}

{#snippet body(list: Block[])}
	{#each list as b, i (i)}
		{#if b.type === 'paragraph'}
			<p class={cn(lh, 'whitespace-pre-line')}>{@render line(b.spans)}</p>
		{:else if b.type === 'heading'}
			<p
				role="heading"
				aria-level={b.level + 2}
				class={cn('font-semibold', lh, b.level <= 2 && !dense && 'mt-2 text-[17px]')}
			>
				{@render line(b.spans)}
			</p>
		{:else if b.type === 'code'}
			<div class="group relative">
				<pre
					class={cn(
						'overflow-x-auto rounded-lg border bg-muted px-3.5 font-mono leading-5',
						dense ? 'py-2 text-xs' : 'py-3 text-[13px]'
					)}>{b.text}</pre>
				<div class="absolute top-1.5 right-1.5 flex items-center gap-2">
					{#if b.lang}
						<span class="text-[11px] text-muted-foreground">{b.lang}</span>
					{/if}
					<button
						type="button"
						class="rounded-md border bg-background px-2 py-0.5 text-[11px] font-medium opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100"
						onclick={() => copy(b.text)}
					>
						Copy
					</button>
				</div>
			</div>
		{:else if b.type === 'list'}
			<div role="list" class="flex flex-col gap-1">
				{#each b.items as it, j (j)}
					<div
						role="listitem"
						class={cn('flex gap-2', lh)}
						style="padding-left: {it.level * 1.25}rem"
					>
						<span class="w-5 shrink-0 text-right text-muted-foreground tabular-nums">
							{it.marker}
						</span>
						<span class="min-w-0 flex-1">{@render line(it.spans)}</span>
					</div>
				{/each}
			</div>
		{:else if b.type === 'quote'}
			<blockquote class="flex flex-col gap-3 border-l-2 pl-4 text-muted-foreground">
				{@render body(b.blocks)}
			</blockquote>
		{:else if b.type === 'table'}
			<div class="overflow-x-auto">
				<table class="border-collapse text-sm leading-6">
					<thead>
						<tr>
							{#each b.head as cell, j (j)}
								<th class="border-b px-3 py-1.5 text-left font-semibold first:pl-0">
									{@render line(cell)}
								</th>
							{/each}
						</tr>
					</thead>
					<tbody>
						{#each b.rows as row, j (j)}
							<tr>
								{#each row as cell, k (k)}
									<td class="border-b border-border/60 px-3 py-1.5 align-top first:pl-0">
										{@render line(cell)}
									</td>
								{/each}
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{:else}
			<hr />
		{/if}
	{/each}
{/snippet}

<div
	class={cn(
		'flex flex-col [overflow-wrap:anywhere]',
		dense ? 'gap-2 text-sm' : 'gap-3 text-[15px]',
		className
	)}
>
	{@render body(parsed)}
</div>
