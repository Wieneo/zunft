<script lang="ts">
	import { untrack } from 'svelte';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import type { RunEvent } from '#lib/api/client.js';
	import { formatClock } from '#lib/format.js';

	// A run's transcript as a terminal: Zunft's and the runner's notes, what the model got, what
	// it answered (text and tool calls), and calls to Zunft's tools. While the run is active it
	// follows new output; scrolling up pauses that until the reader jumps back to the end.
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

	let box: HTMLDivElement | undefined = $state();
	let follow = $state(untrack(() => active));
	let seenWhenPaused = $state(0);
	const unseen = $derived(follow ? 0 : Math.max(0, events.length - seenWhenPaused));

	// Keep the end in view while following: after every update, and when following resumes.
	$effect(() => {
		void events.length;
		if (follow && box) box.scrollTop = box.scrollHeight;
	});

	function onscroll() {
		if (!box) return;
		const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 32;
		if (atEnd !== follow) {
			follow = atEnd;
			if (!atEnd) seenWhenPaused = events.length;
		}
	}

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
				class="mt-1 max-h-80 overflow-auto border-l-2 border-zinc-800 pl-3 whitespace-pre-wrap text-zinc-400">{clip(
					out,
					8000
				)}</pre>
		</details>
	{/if}
{/snippet}

<section
	class="relative flex h-[calc(100dvh-10rem)] min-h-[24rem] dark-scroll flex-col overflow-hidden rounded-xl border border-zinc-800 bg-zinc-950 text-zinc-200 shadow-sm"
	aria-label="Transcript"
>
	<header
		class="flex shrink-0 items-center justify-between gap-3 border-b border-zinc-800 px-4 py-2 font-mono text-xs"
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
		bind:this={box}
		{onscroll}
		class="min-h-0 flex-1 overflow-y-auto px-4 py-3 font-mono text-[12.5px] leading-relaxed"
		role="log"
		aria-live={active && follow ? 'polite' : 'off'}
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
											class="mt-1 max-h-96 overflow-auto border-l-2 border-zinc-800 pl-3 whitespace-pre-wrap text-zinc-400">{text(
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
									<pre
										class="max-h-60 overflow-auto whitespace-pre-wrap text-zinc-400">{JSON.stringify(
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

	{#if !follow && events.length}
		<button
			type="button"
			class="absolute right-4 bottom-4 flex items-center gap-1.5 rounded-full border border-zinc-700 bg-zinc-900 px-3 py-1.5 font-mono text-xs text-zinc-100 shadow-lg hover:bg-zinc-800"
			onclick={() => (follow = true)}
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
