<script lang="ts">
	import { untrack } from 'svelte';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import type { RunEvent } from '#lib/api/client.js';
	import { formatClock } from '#lib/format.js';

	// A run's transcript as a terminal: Zunft's and the runner's notes, what the model got, what
	// it answered (text and tool calls), and calls to Zunft's tools. It is as long as it is and
	// scrolls with its page: nothing in it has a scroll bar of its own, and long output is folded.
	// While the run is active and the reader is at its end, it follows new output; scrolling up
	// pauses that until the reader goes back to the end.
	let {
		events,
		active,
		pending = false
	}: { events: RunEvent[]; active: boolean; pending?: boolean } = $props();

	type Message = {
		role: string;
		content?: unknown;
		reasoning?: string;
		tool_call_id?: string;
		tool_calls?: { id: string; function: { name: string; arguments: string } }[];
	};

	let section: HTMLElement | undefined = $state();
	let end: HTMLElement | undefined = $state();
	// Whether the transcript's end is on screen, and whether any of it is.
	let atEnd = $state(true);
	let inView = $state(false);
	let seenWhenPaused = $state(0);
	const follow = $derived(active && atEnd);
	const unseen = $derived(atEnd ? 0 : Math.max(0, events.length - seenWhenPaused));

	function measure() {
		if (!section || !end) return;
		const box = section.getBoundingClientRect();
		inView = box.top < window.innerHeight && box.bottom > 0;
		const now = end.getBoundingClientRect().top - window.innerHeight < 48;
		if (now === atEnd) return;
		atEnd = now;
		if (!now) seenWhenPaused = untrack(() => events.length);
	}
	const toEnd = (smooth = true) =>
		end?.scrollIntoView({ block: 'end', behavior: smooth ? 'smooth' : 'auto' });

	// Keep the end in view while following; else only note where the reader is.
	$effect(() => {
		void events.length;
		if (untrack(() => follow)) toEnd(false);
		else measure();
	});

	function text(content: unknown): string {
		if (typeof content === 'string') return content;
		if (Array.isArray(content)) {
			return content
				.map((p: { text?: string }) => (typeof p?.text === 'string' ? p.text : ''))
				.join('');
		}
		return '';
	}

	// What a tool call does, in one line: the shell command, a path, or its arguments.
	function callSummary(args: string): string {
		try {
			const a = JSON.parse(args) as Record<string, unknown>;
			for (const k of ['command', 'file_path', 'path', 'pattern', 'query', 'prompt']) {
				if (typeof a[k] === 'string') return a[k];
			}
			return JSON.stringify(a);
		} catch {
			return args;
		}
	}

	// A tool's result arrives with the next model call; like a terminal, it's shown under the
	// call it answers. Results without a call stay where they arrived.
	const calls = $derived.by(() => {
		const results = new Map<string, string>();
		const called = new Set<string>();
		let lastOutput = -1;
		for (const e of events) {
			if (e.kind === 'output') {
				lastOutput = e.id;
				const m = (e.data as { message?: Message }).message;
				for (const c of m?.tool_calls ?? []) called.add(c.id);
			} else if (e.kind === 'input') {
				for (const m of (e.data as { messages?: Message[] }).messages ?? []) {
					if (m.role === 'tool' && m.tool_call_id) results.set(m.tool_call_id, text(m.content));
				}
			}
		}
		return { results, called, lastOutput };
	});

	// Model calls whose only new messages are tool results have nothing left to show here.
	const shown = $derived(
		events.filter(
			(e) =>
				e.kind !== 'input' ||
				((e.data as { messages?: Message[] }).messages ?? []).some(
					(m) => m.role !== 'tool' || !calls.called.has(m.tool_call_id ?? '')
				)
		)
	);

	const clip = (s: string, n = 1500) => (s.length > n ? s.slice(0, n) + '…' : s);
	const lines = (s: string) => s.split('\n').length;
	const isShell = (name: string) => name === 'bash' || name === 'shell';
</script>

{#snippet result(out: string)}
	{#if lines(out.trim()) <= 1 && out.length <= 200}
		<p class="pl-4 break-all whitespace-pre-wrap text-zinc-400">
			↳ {out.trim() || '(no output)'}
		</p>
	{:else}
		<details class="pl-4">
			<summary class="cursor-pointer text-zinc-500 hover:text-zinc-300">
				↳ {lines(out)}
				{lines(out) === 1 ? 'line' : 'lines'}, {out.length.toLocaleString('en')} characters
			</summary>
			<pre
				class="mt-1 border-l-2 border-zinc-800 pl-3 break-words whitespace-pre-wrap text-zinc-400">{clip(
					out,
					8000
				)}</pre>
		</details>
	{/if}
{/snippet}

<svelte:window onscroll={measure} onresize={measure} />

<section
	bind:this={section}
	class="dark-scroll rounded-xl bg-zinc-950 text-zinc-200"
	aria-label="Transcript"
>
	<header
		class="sticky top-[calc(var(--bar)+1px)] z-10 flex items-center justify-between gap-3 rounded-t-xl border-b border-zinc-800 bg-zinc-950 px-4 py-2 font-mono text-xs"
	>
		<span class="flex items-center gap-2">
			<span class="font-semibold text-zinc-100">Transcript</span>
			<span class="text-zinc-500">{events.length.toLocaleString('en')} events</span>
		</span>
		{#if active}
			<span class="flex items-center gap-1.5 text-emerald-400">
				<span class="size-1.5 animate-pulse rounded-full bg-emerald-400"></span>
				{follow ? 'Live, following' : 'Live, paused'}
			</span>
		{:else}
			<span class="text-zinc-500">Ended</span>
		{/if}
	</header>

	<div
		class="px-4 py-3 font-mono text-[12.5px] leading-relaxed"
		role="log"
		aria-live={follow ? 'polite' : 'off'}
	>
		{#if !events.length}
			<p class="text-zinc-500">
				{pending || active ? 'Waiting for the run to start…' : 'Nothing recorded.'}
			</p>
		{/if}
		<ol class="flex flex-col gap-1.5">
			{#each shown as e (e.id)}
				<li class="grid grid-cols-[4.75rem_minmax(0,1fr)] gap-2">
					<span class="text-zinc-600 select-none">{formatClock(e.at)}</span>
					<div class="flex min-w-0 flex-col gap-1">
						{#if e.kind === 'note'}
							<p class="whitespace-pre-wrap text-sky-300">
								<span class="mr-2 text-sky-500 select-none">zunft ›</span>{(
									e.data as { text: string }
								).text}
							</p>
						{:else if e.kind === 'input'}
							{#each (e.data as { messages: Message[] }).messages as m, i (i)}
								{#if m.role === 'system'}
									<details>
										<summary class="cursor-pointer text-zinc-500 hover:text-zinc-300">
											system prompt · {text(m.content).length.toLocaleString('en')} characters
										</summary>
										<pre
											class="mt-1 border-l-2 border-zinc-800 pl-3 break-words whitespace-pre-wrap text-zinc-400">{text(
												m.content
											)}</pre>
									</details>
								{:else if m.role === 'tool'}
									{#if !calls.called.has(m.tool_call_id ?? '')}
										{@render result(text(m.content))}
									{/if}
								{:else}
									{@const body = text(m.content)}
									{#if lines(body) > 8}
										<details>
											<summary class="cursor-pointer truncate hover:text-zinc-100">
												<span class="mr-2 text-violet-400">{m.role} ›</span>{body.split('\n')[0]}
												<span class="text-zinc-500"> · {lines(body)} lines</span>
											</summary>
											<p class="mt-1 border-l-2 border-zinc-800 pl-3 whitespace-pre-wrap">
												{clip(body, 8000)}
											</p>
										</details>
									{:else}
										<p class="whitespace-pre-wrap">
											<span class="mr-2 text-violet-400 select-none">{m.role} ›</span>{clip(
												body,
												4000
											)}
										</p>
									{/if}
								{/if}
							{/each}
						{:else if e.kind === 'output'}
							{@const m = (e.data as { message: Message }).message}
							{#if m.reasoning}
								<details>
									<summary class="cursor-pointer text-zinc-500 hover:text-zinc-300">
										thinking
									</summary>
									<p class="mt-1 border-l-2 border-zinc-800 pl-3 whitespace-pre-wrap text-zinc-500">
										{clip(m.reasoning, 4000)}
									</p>
								</details>
							{/if}
							{#if text(m.content)}
								<p class="whitespace-pre-wrap text-zinc-100">{text(m.content)}</p>
							{/if}
							{#each m.tool_calls ?? [] as c (c.id)}
								{@const what = callSummary(c.function.arguments)}
								<p class="flex min-w-0 gap-2">
									{#if isShell(c.function.name)}
										<span class="shrink-0 text-emerald-400 select-none">$</span>
										<span class="break-all whitespace-pre-wrap text-zinc-100">{what}</span>
									{:else}
										<span class="shrink-0 text-emerald-400">{c.function.name}</span>
										<span class="truncate text-zinc-300" title={what}>{what}</span>
									{/if}
								</p>
								{#if calls.results.has(c.id)}
									{@render result(calls.results.get(c.id) ?? '')}
								{:else if active && e.id === calls.lastOutput}
									<p class="pl-4 text-zinc-600">↳ running…</p>
								{/if}
							{/each}
						{:else if e.kind === 'tool'}
							{@const t = e.data as {
								name: string;
								input: unknown;
								result: string;
								failed: boolean;
							}}
							<details>
								<summary class="cursor-pointer text-amber-300 hover:text-amber-200">
									zunft · {t.name}{#if t.failed}<span class="text-red-400"> · failed</span>{/if}
								</summary>
								<div class="mt-1 flex flex-col gap-1 border-l-2 border-zinc-800 pl-3">
									<pre class="break-words whitespace-pre-wrap text-zinc-400">{JSON.stringify(
											t.input,
											null,
											2
										)}</pre>
									<p class={['whitespace-pre-wrap', t.failed ? 'text-red-300' : 'text-zinc-400']}>
										{clip(t.result)}
									</p>
								</div>
							</details>
						{/if}
					</div>
				</li>
			{/each}
		</ol>
		{#if active && events.length}
			<span
				class="mt-1 ml-[5.25rem] inline-block h-4 w-2 animate-pulse bg-zinc-400"
				aria-hidden="true"
			></span>
		{/if}
	</div>

	<span bind:this={end} aria-hidden="true"></span>

	{#if inView && !atEnd && events.length}
		<button
			type="button"
			class="fixed right-(--gx) bottom-4 z-20 flex items-center gap-1.5 rounded-full border border-zinc-700 bg-zinc-900 px-3 py-1.5 font-mono text-xs text-zinc-100 shadow-lg hover:bg-zinc-800"
			onclick={() => toEnd()}
		>
			<ArrowDown class="size-3.5" />
			{#if active}
				{unseen ? `${unseen} new · follow` : 'Follow'}
			{:else}
				Jump to end
			{/if}
		</button>
	{/if}
</section>
