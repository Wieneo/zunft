<script lang="ts">
	import { tick } from 'svelte';
	import Check from '@lucide/svelte/icons/check';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Minus from '@lucide/svelte/icons/minus';
	import { Spinner } from '#lib/components/ui/spinner/index.js';
	import type { ChatLookup } from '#lib/api/client.js';
	import { cn } from '#lib/utils.js';

	// What happened on the way to an answer, as OpenCode shows it: one line that says what goes on
	// now, and under it a log of a fixed height in the order it happened, the model's thoughts
	// and Zunft's lookups after one another. While the model works, the log shows its newest
	// lines; once the answer is being written, it folds to the one line, which opens it again.
	// Nothing in it changes its size while it works, so switching between thinking and looking
	// something up doesn't move the page.
	type Lookup = ChatLookup & { running?: boolean };
	let {
		thinking,
		lookups,
		ms = 0,
		since = null,
		working = false,
		answering = false
	}: {
		thinking: string;
		/** Zunft's lookups, each with where it came in the thinking (`at`). */
		lookups: Lookup[];
		/** How long the model thought before the stretch it may be in now. */
		ms?: number;
		/** When the stretch of thinking it is in now began, as Date.now() then. */
		since?: number | null;
		/** The answer is still being made. */
		working?: boolean;
		/** Its text is being written: the log folds. */
		answering?: boolean;
	} = $props();

	type Entry =
		| { kind: 'thought'; text: string; key: string }
		| { kind: 'lookup'; lookup: Lookup; key: string };

	// A suggested case shows as its card, not as something looked up.
	const looked = $derived(lookups.filter((l) => !l.case));
	const entries = $derived.by(() => {
		const out: Entry[] = [];
		let from = 0;
		const sorted = [...looked].sort((a, b) => a.at - b.at);
		for (const l of sorted) {
			const at = Math.min(Math.max(l.at, from), thinking.length);
			const text = thinking.slice(from, at).trim();
			if (text) out.push({ kind: 'thought', text, key: `t${from}` });
			out.push({ kind: 'lookup', lookup: l, key: `l${l.id}` });
			from = at;
		}
		const rest = thinking.slice(from).trim();
		if (rest) out.push({ kind: 'thought', text: rest, key: `t${from}` });
		return out;
	});

	let opened = $state(false);
	let log = $state<HTMLElement>();
	let now = $state(Date.now());
	$effect(() => {
		if (since === null) return;
		now = Date.now(); // the clock starts with the stretch, not at its last tick
		const id = setInterval(() => (now = Date.now()), 250);
		return () => clearInterval(id);
	});
	const seconds = $derived(Math.round((ms + (since !== null ? now - since : 0)) / 1000));
	const running = $derived(looked.find((l) => l.running));
	const live = $derived(working && !answering);
	const open = $derived(entries.length > 0 && (live || opened));

	// While it works, the newest lines are what shows.
	$effect(() => {
		void [entries.length, thinking.length];
		if (live) void tick().then(() => log && (log.scrollTop = log.scrollHeight));
	});

	const summary = $derived.by(() => {
		const parts: string[] = [];
		if (thinking.trim()) parts.push(seconds ? `Thought for ${seconds} s` : 'Thought');
		if (looked.length) {
			const n = looked.length === 1 ? 'one thing' : `${looked.length} things`;
			parts.push(parts.length ? `looked ${n} up` : `Looked ${n} up`);
		}
		return parts.join(' · ');
	});
</script>

{#if working || entries.length}
	<div class="flex flex-col gap-1.5 text-[13px] leading-5 text-muted-foreground">
		{#if working}
			<!-- What goes on now. It keeps its place while the steps change. -->
			<p class="flex min-h-5 items-center gap-2">
				<Spinner class="size-3.5 shrink-0" />
				<span class="truncate">
					{#if running}
						Zunft is {running.doing}…
					{:else if since !== null}
						{seconds ? `Thinking · ${seconds} s` : 'Thinking…'}
					{:else if answering}
						Writing the answer…
					{:else if entries.at(-1)?.kind === 'lookup'}
						Reading what Zunft found…
					{:else}
						Working…
					{/if}
				</span>
				{#if answering && entries.length}
					<button
						type="button"
						class="ml-1 shrink-0 text-xs hover:text-foreground"
						aria-expanded={opened}
						onclick={() => (opened = !opened)}
					>
						{opened ? 'Hide the steps' : 'Show the steps'}
					</button>
				{/if}
			</p>
		{:else}
			<button
				type="button"
				class="flex w-fit items-center gap-1.5 hover:text-foreground"
				aria-expanded={opened}
				onclick={() => (opened = !opened)}
			>
				<ChevronRight class={cn('size-3.5 transition-transform', opened && 'rotate-90')} />
				{summary}
			</button>
		{/if}
		{#if open}
			<div
				bind:this={log}
				class={cn(
					'flex max-h-[7.5rem] flex-col gap-1.5 border-l pl-3.5 [overflow-wrap:anywhere]',
					// While it works, the log follows by itself and its top fades, as the lines above
					// have gone by; afterwards it scrolls.
					live ? 'overflow-hidden mask-t-from-70%' : 'overflow-y-auto overscroll-contain'
				)}
			>
				{#each entries as e (e.key)}
					{#if e.kind === 'thought'}
						<p class="whitespace-pre-wrap">{e.text}</p>
					{:else}
						<p class="flex items-baseline gap-2 text-foreground/80">
							{#if e.lookup.running}
								<Spinner class="size-3 shrink-0 translate-y-0.5" />
								<span>{e.lookup.doing}…</span>
							{:else if e.lookup.failed}
								<!-- A miss on the way (a name guessed wrong) is part of looking. -->
								<Minus class="size-3 shrink-0 translate-y-0.5" />
								<span>Tried {e.lookup.doing}, without a result</span>
							{:else}
								<Check class="size-3 shrink-0 translate-y-0.5" />
								<span>{e.lookup.did.charAt(0).toUpperCase() + e.lookup.did.slice(1)}</span>
							{/if}
						</p>
					{/if}
				{/each}
			</div>
		{/if}
	</div>
{/if}
