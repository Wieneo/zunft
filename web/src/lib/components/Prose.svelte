<script lang="ts">
	import Markdown from '#lib/components/Markdown.svelte';
	import { cn } from '#lib/utils.js';

	// Text an agent wrote for people (D121), wherever a case shows it: rendered as Markdown, in
	// lines short enough to read, and folded after `lines` lines with a press for the rest, so a
	// long text doesn't push what comes after it off the screen. Without `lines` it stands whole.
	// New texts fit unfolded (the agents' limits are what is shown here); the fold is for older
	// ones and for texts a person made longer.
	// With `press` off the text has no press of its own: what holds it (an option's line, a
	// task's line) opens it by setting `whole`.
	let {
		text,
		lines = 0,
		whole = $bindable(false),
		press = true,
		class: className = ''
	}: { text: string; lines?: number; whole?: boolean; press?: boolean; class?: string } = $props();

	// One line of the dense Markdown this sets: leading-6.
	const line = 24;
	// A line or two over the fold isn't worth a press: the text stands whole then. Where what
	// holds the text opens it, the fold is exact, so every teaser is the same height.
	const slack = $derived(press ? 2 * line : 0);

	let body = $state<HTMLElement | null>(null);
	let height = $state(0);
	$effect(() => {
		const el = body;
		if (!el) return;
		const seen = new ResizeObserver(() => (height = el.offsetHeight));
		seen.observe(el);
		return () => seen.disconnect();
	});

	const max = $derived(lines * line);
	const folds = $derived(lines > 0 && height > max + slack);
	const more = $derived(Math.max(1, Math.round((height - max) / line)));
	// Until it is measured, the text is held to the most it may take unfolded, so a long one
	// doesn't flash whole first.
	const limit = $derived(!lines || whole ? null : folds ? max : max + slack);
</script>

<div class={cn('flex max-w-[46rem] flex-col items-start gap-1', className)}>
	<div
		class="w-full overflow-hidden"
		style:max-height={limit === null ? undefined : `${limit}px`}
		style:mask-image={folds && !whole
			? 'linear-gradient(to bottom, #000 calc(100% - 1.25rem), transparent)'
			: undefined}
	>
		<div bind:this={body}><Markdown {text} dense /></div>
	</div>
	{#if folds && press}
		<button
			type="button"
			class="text-[13px] leading-5 font-medium text-primary hover:underline"
			aria-expanded={whole}
			onclick={() => (whole = !whole)}
		>
			{whole ? 'Show less' : `Show all of it · ${more} more ${more === 1 ? 'line' : 'lines'}`}
		</button>
	{/if}
</div>
