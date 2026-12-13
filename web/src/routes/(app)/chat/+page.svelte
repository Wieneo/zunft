<script lang="ts">
	import { tick } from 'svelte';
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import { toast } from 'svelte-sonner';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ArrowUpRight from '@lucide/svelte/icons/arrow-up-right';
	import RotateCw from '@lucide/svelte/icons/rotate-cw';
	import Plus from '@lucide/svelte/icons/plus';
	import Square from '@lucide/svelte/icons/square';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Logo from '#lib/components/Logo.svelte';
	import Markdown from '#lib/components/Markdown.svelte';
	import SplitView from '#lib/components/SplitView.svelte';
	import Activity from '#lib/components/Activity.svelte';
	import { api, unwrap, type ChatLookup, type SuggestedCase } from '#lib/api/client.js';
	import { ask, basisLabel, chat, stop } from '#lib/chat.svelte.js';
	import { chatThreadQuery, chatThreadsQuery, reposQuery } from '#lib/queries.js';
	import { openNewCase } from '#lib/new-case.svelte.js';
	import { formatDateTime, shortAge } from '#lib/format.js';
	import { rowClass } from '#lib/split.js';
	import { cn } from '#lib/utils.js';

	// The chat (D117): a person asks, and the model answers with what Zunft knows in its reach:
	// the team's memory, every repository's summary and code, the services, Jira. It only reads.
	// Each answer shows what Zunft looked up for it and says what it rests on. The chats are the
	// person's own; the one shown is in the address, so Back and a reload return to it.
	const qc = useQueryClient();
	const threads = createQuery(() => chatThreadsQuery());
	const repos = createQuery(() => reposQuery());

	const selectedId = $derived(page.url.searchParams.get('thread'));
	const thread = createQuery(() => ({
		...chatThreadQuery(selectedId ?? '', chat.live?.thread === selectedId),
		enabled: !!selectedId
	}));
	// The answer in the making, when it belongs to what this page shows.
	const live = $derived(chat.live && chat.live.thread === selectedId ? chat.live : null);
	// The turns as kept. While an answer is made here, the turn the server keeps for it is left
	// out: the live one stands in its place.
	const turns = $derived(
		(thread.data?.turns ?? []).filter(
			(t, i, all) => !(live && i === all.length - 1 && t.status === 'running')
		)
	);

	// A chat with nothing in it yet: no thread chosen, or one without a question.
	const fresh = $derived(
		!live && !turns.length && (!selectedId || (thread.isSuccess && !thread.data?.turns.length))
	);

	function open(id: string | null, replace = false) {
		const to = (
			id ? `${resolve('/(app)/chat')}?thread=${id}` : resolve('/(app)/chat')
		) as ResolvedPathname;
		void goto(to, { replace, reset: false });
	}

	let question = $state('');
	let input = $state<HTMLElement>();
	let pane = $state<HTMLElement>();

	// The conversation stays at its end while an answer grows, unless the person scrolled up to
	// read something. Beside the list it scrolls in its own pane; on a narrow window, where the
	// two stack, the page scrolls.
	const wide = () => matchMedia('(min-width: 1024px)').matches;
	let atEnd = true;
	function follow() {
		const el = wide() ? pane : document.scrollingElement;
		if (el) atEnd = el.scrollHeight - el.scrollTop - el.clientHeight < 120;
	}
	function toEnd() {
		void tick().then(() => {
			const el = wide() ? pane : document.scrollingElement;
			el?.scrollTo({ top: el.scrollHeight });
		});
	}
	$effect(() => {
		const el = pane;
		el?.addEventListener('scroll', follow, { passive: true });
		window.addEventListener('scroll', follow, { passive: true });
		return () => {
			el?.removeEventListener('scroll', follow);
			window.removeEventListener('scroll', follow);
		};
	});
	$effect(() => {
		// Whenever the answer grows.
		void [live?.text.length, live?.lookups.length, live?.waiting, live?.thought.length];
		if (atEnd) toEnd();
	});
	$effect(() => {
		// A chat opens at its end.
		void [selectedId, thread.data?.id];
		atEnd = true;
		toEnd();
	});

	async function send(text = question) {
		const q = text.trim();
		if (!q || chat.live) return;
		question = '';
		atEnd = true;
		const failure = await ask(qc, selectedId, q, (id) => {
			if (id !== selectedId) open(id, true);
		});
		if (failure) {
			toast.error(failure);
			// The question isn't lost when nothing was kept of it.
			if (!question) question = q;
		}
		void tick().then(() => input?.focus());
	}

	function keydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
			e.preventDefault();
			void send();
		}
	}

	// Deleting takes a second press on the same row.
	let deleting = $state<string | null>(null);
	async function remove(id: string) {
		if (deleting !== id) {
			deleting = id;
			setTimeout(() => {
				if (deleting === id) deleting = null;
			}, 4000);
			return;
		}
		deleting = null;
		try {
			await unwrap(api.DELETE('/api/chat/threads/{id}', { params: { path: { id } } }));
			if (id === selectedId) open(null, true);
			void qc.invalidateQueries({ queryKey: ['chat-threads'] });
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	// What to ask, for a first question: about a repository Zunft knows, if there is one.
	const starters = $derived.by(() => {
		const repo = (repos.data ?? []).find((r) => !r.archivedAt)?.name;
		return [
			repo
				? `What is ${repo} for, and how do I build and test it?`
				: 'Which repositories do we have, and what is each for?',
			'Which of our services depend on each other, and how?',
			'What has the team learned that I should know before my first change?'
		];
	});

	const suggested = (lookups: ChatLookup[]) =>
		lookups.map((l) => l.case).filter((c): c is SuggestedCase => !!c);
	const sources = (lookups: ChatLookup[]) => {
		const seen: Record<string, boolean> = {};
		return lookups
			.flatMap((l) => l.sources)
			.filter((s) => (seen[s.kind + s.label] ? false : (seen[s.kind + s.label] = true)));
	};
</script>

<svelte:head><title>Chat · Zunft</title></svelte:head>

{#snippet again(id: number, q: string)}
	<!-- The last question that got no full answer can be asked again. -->
	{#if !chat.live && id === turns.at(-1)?.id}
		<Button variant="outline" size="sm" onclick={() => send(q)}>
			<RotateCw /> Ask again
		</Button>
	{/if}
{/snippet}

{#snippet cases(list: SuggestedCase[])}
	{#each list as c (c.id)}
		<section class="flex flex-col gap-2 rounded-xl border px-5 py-4" aria-label="A suggested case">
			<h3
				class="text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
			>
				Suggested case · {c.repo}
			</h3>
			<p class="font-display text-lg leading-6 font-semibold">{c.title}</p>
			<p class="line-clamp-4 text-sm leading-6 whitespace-pre-wrap text-muted-foreground">
				{c.description}
			</p>
			<div class="mt-1 flex flex-wrap items-center gap-3">
				<Button
					onclick={() =>
						openNewCase({ repoId: c.repoId, title: c.title, description: c.description })}
				>
					Open this case…
				</Button>
				<p class="flex-[1_1_14rem] text-xs leading-4 text-muted-foreground">
					Nothing has started. You can edit it first; then the Architect plans it and the Engineer
					builds it.
				</p>
			</div>
		</section>
	{/each}
{/snippet}

{#snippet composer()}
	<!-- The question is typed into an editable block, not a text field: browsers and password
	     managers offer to fill in passwords in text fields whatever the field says it is, and
	     leave editable blocks alone. It takes plain text only, so nothing pasted brings markup. -->
	<div
		role="group"
		aria-label="Ask"
		class="mx-auto flex w-full max-w-[54rem] flex-col rounded-2xl border bg-background shadow-[0_2px_10px_rgb(22_19_58/0.07)] transition-shadow focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/40"
	>
		<div class="relative">
			<!-- An emptied block keeps a line break of its own. -->
			{#if !question.replace(/\n$/, '')}
				<span
					class="pointer-events-none absolute inset-x-4 top-3.5 truncate text-[15px] leading-6 text-muted-foreground"
					aria-hidden="true"
				>
					Ask about our code, services and decisions…
				</span>
			{/if}
			<div
				bind:this={input}
				bind:innerText={question}
				contenteditable="plaintext-only"
				role="textbox"
				tabindex="0"
				aria-multiline="true"
				aria-label="Your question"
				aria-placeholder="Ask about our code, services and decisions…"
				onkeydown={keydown}
				class="max-h-52 min-h-12 w-full overflow-y-auto px-4 pt-3.5 pb-1 text-[15px] leading-6 break-words whitespace-pre-wrap outline-none"
			></div>
		</div>
		<div class="flex items-center gap-3 py-2 pr-2 pl-4">
			<p class="min-w-0 flex-1 truncate text-xs leading-4 text-muted-foreground">
				{#if chat.live && !live}
					Zunft is still answering in another chat.
				{:else}
					It only reads. <span class="max-sm:hidden">
						Enter sends, Shift+Enter starts a new line.
					</span>
				{/if}
			</p>
			{#if chat.live}
				<Button type="button" variant="outline" class="h-9 rounded-xl px-3.5" onclick={stop}>
					<Square class="size-3 fill-current" /> Stop
				</Button>
			{:else}
				<Button
					type="button"
					class="size-9 rounded-xl"
					disabled={!question.trim()}
					aria-label="Ask"
					onclick={() => send()}
				>
					<ArrowUp class="size-[18px]" strokeWidth={2.4} />
				</Button>
			{/if}
		</div>
	</div>
{/snippet}

<div class="fill-window">
	<div class="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b px-(--gx) py-2.5">
		<h1 class="text-xl leading-8 font-bold">Chat</h1>
		<Button variant="outline" size="sm" onclick={() => open(null)} disabled={!selectedId}>
			<Plus /> New chat
		</Button>
		{#if selectedId}
			<Button variant="ghost" size="sm" class="lg:hidden" onclick={() => open(null)}>
				All chats
			</Button>
		{/if}
		<span class="flex-1"></span>
		<p class="text-[13px] leading-5 text-muted-foreground max-sm:hidden">
			Your chats are yours alone. One is deleted 90 days after its last question.
		</p>
	</div>

	<!-- On a narrow window an open chat has the page to itself; the list is one press away. -->
	<SplitView
		label="Your chats"
		bind:detailElement={pane}
		listWidth="19rem"
		listClass={selectedId || live ? 'max-lg:hidden' : ''}
	>
		{#snippet list()}
			{#if threads.isPending}
				<div
					class="flex flex-col gap-2 px-(--gx) py-4"
					aria-busy="true"
					aria-label="Loading your chats"
				>
					{#each { length: 3 }, i (i)}
						<Skeleton class="h-9 w-full rounded-lg" />
					{/each}
				</div>
			{:else}
				{#each threads.data ?? [] as t (t.id)}
					<div
						class={cn(
							rowClass(t.id === selectedId),
							'group/row flex-row items-center gap-2 py-0 pr-2'
						)}
					>
						<button
							type="button"
							class="flex min-w-0 flex-1 items-baseline gap-2 py-2.5 text-left"
							aria-current={t.id === selectedId}
							onclick={() => open(t.id)}
						>
							<span class="min-w-0 flex-1 truncate text-sm leading-5 font-medium">{t.title}</span>
							<time
								datetime={t.updatedAt}
								title={formatDateTime(t.updatedAt)}
								class="shrink-0 text-xs text-muted-foreground tabular-nums"
							>
								{shortAge(t.updatedAt)}
							</time>
						</button>
						<button
							type="button"
							class={cn(
								'grid h-7 shrink-0 place-items-center rounded-md px-1.5 text-xs font-medium transition-opacity',
								deleting === t.id
									? 'bg-destructive text-white'
									: 'text-muted-foreground opacity-0 group-hover/row:opacity-100 hover:bg-background hover:text-destructive focus-visible:opacity-100'
							)}
							aria-label={deleting === t.id
								? 'Press again to delete this chat'
								: 'Delete this chat'}
							title={deleting === t.id ? 'Press again to delete' : 'Delete this chat'}
							onclick={() => remove(t.id)}
						>
							{#if deleting === t.id}Delete{:else}<Trash2 class="size-3.5" />{/if}
						</button>
					</div>
				{:else}
					<p class="px-(--gx) py-4 text-sm leading-6 text-muted-foreground">
						No chats yet. Ask something, and it is kept here.
					</p>
				{/each}
			{/if}
		{/snippet}

		{#snippet detail()}
			<div
				class="mx-auto flex w-full max-w-[calc(54rem+2*var(--pad))] flex-1 flex-col gap-9 px-(--pad) pt-7 pb-8"
			>
				{#if selectedId && thread.isPending}
					<div class="flex flex-col gap-3" aria-busy="true" aria-label="Loading the chat">
						<Skeleton class="h-10 w-2/3 self-end rounded-2xl" />
						<Skeleton class="h-24 w-full rounded-lg" />
					</div>
				{:else if selectedId && thread.isError}
					<p class="text-sm text-muted-foreground">
						This chat is gone, or it isn't yours.
						<button
							type="button"
							class="font-medium text-primary hover:underline"
							onclick={() => open(null)}
						>
							Start a new one.
						</button>
					</p>
				{:else if fresh}
					<!-- A new chat starts in the middle of the page: the question's field, and what
					     one might ask. -->
					<div class="m-auto flex w-full max-w-2xl flex-col items-center gap-5 py-10">
						<Logo class="size-11" />
						<h2 class="text-center font-display text-3xl leading-9 font-bold tracking-tight">
							Ask what the company knows
						</h2>
						<p class="max-w-xl text-center text-[15px] leading-7 text-muted-foreground">
							The model answers with Zunft in its reach: the team's memory, every repository's
							summary and code, the services, and Jira. Each answer shows what was looked up for it,
							and says so when it rests on the model alone.
						</p>
						<div class="w-full pt-1">{@render composer()}</div>
						<div class="flex w-full flex-col">
							{#each starters as s (s)}
								<button
									type="button"
									class="flex items-center gap-2.5 rounded-lg px-4 py-2 text-left text-sm leading-6 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
									onclick={() => send(s)}
								>
									<ArrowUpRight class="size-3.5 shrink-0" />
									{s}
								</button>
							{/each}
						</div>
					</div>
				{/if}

				{#each turns as t (t.id)}
					<article class="flex flex-col gap-3.5">
						<p
							class="max-w-[85%] self-end rounded-2xl bg-secondary px-4 py-2.5 text-[15px] leading-6 [overflow-wrap:anywhere] whitespace-pre-wrap text-secondary-foreground"
						>
							{t.question}
						</p>
						<Activity
							thinking={t.thinking}
							lookups={t.lookups}
							ms={t.thinkingMs}
							working={t.status === 'running'}
							answering={!!t.answer}
						/>
						{#if t.answer}
							<Markdown text={t.answer} />
						{/if}
						{@render cases(suggested(t.lookups))}
						{#if t.status === 'running'}
							<!-- Answered in another window: the activity above says so. -->
						{:else if t.status === 'failed'}
							<div class="flex flex-wrap items-center gap-x-3 gap-y-2 text-sm">
								<p class="flex items-center gap-2 text-destructive">
									<TriangleAlert class="size-4" />
									{t.error || 'The answer broke off.'}
								</p>
								{@render again(t.id, t.question)}
							</div>
						{:else}
							<div class="flex flex-col gap-2 text-[13px] leading-5">
								<div class="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
									{#if t.status === 'stopped'}
										<span class="rounded-full bg-muted px-2.5 py-0.5 font-medium">Stopped</span>
										{@render again(t.id, t.question)}
									{/if}
									{#if t.answer}
										<span
											class={cn(
												'rounded-full px-2.5 py-0.5 font-medium',
												t.basis === 'model' || t.basis === 'nothing'
													? 'bg-attention-soft text-attention'
													: 'bg-secondary text-secondary-foreground'
											)}
											title={basisLabel[t.basis].hint}
										>
											{basisLabel[t.basis].label}
										</span>
									{/if}
									{#each sources(t.lookups) as s (s.kind + s.label)}
										{#if s.url}
											<!-- A page of Zunft or of Jira, as the server names it. -->
											<!-- eslint-disable svelte/no-navigation-without-resolve -->
											<a
												href={s.url}
												target={s.url.startsWith(location.origin) ? undefined : '_blank'}
												rel="noreferrer noopener"
												class="max-w-full truncate text-muted-foreground underline decoration-border underline-offset-2 hover:text-foreground"
											>
												{s.label}
											</a>
											<!-- eslint-enable svelte/no-navigation-without-resolve -->
										{:else}
											<span class="max-w-full truncate text-muted-foreground">{s.label}</span>
										{/if}
									{/each}
								</div>
								{#if t.unchecked.length}
									<p class="flex items-start gap-2 text-attention">
										<TriangleAlert class="mt-0.5 size-3.5 shrink-0" />
										<span>
											It names what Zunft never showed it:
											{#each t.unchecked as u, i (u)}
												<code class="font-mono text-[12px]">{u}</code>{i < t.unchecked.length - 1
													? ', '
													: ''}
											{/each}. Check {t.unchecked.length === 1 ? 'it' : 'these'} before you rely on the
											answer.
										</span>
									</p>
								{/if}
							</div>
						{/if}
					</article>
				{/each}

				{#if live}
					<article class="flex flex-col gap-3.5" aria-live="polite" aria-busy="true">
						<p
							class="max-w-[85%] self-end rounded-2xl bg-secondary px-4 py-2.5 text-[15px] leading-6 [overflow-wrap:anywhere] whitespace-pre-wrap text-secondary-foreground"
						>
							{live.question}
						</p>
						{#if live.forgotten}
							<p class="text-xs leading-5 text-muted-foreground">
								This chat is long: its first {live.forgotten === 1
									? 'question'
									: `${live.forgotten} questions`}
								no longer fit into what the model reads.
							</p>
						{/if}
						<Activity
							thinking={live.thought}
							lookups={live.lookups}
							ms={live.thoughtMs}
							since={live.thinkingSince}
							working
							answering={live.text !== ''}
						/>
						{#if live.text}
							<Markdown text={live.text} />
						{/if}
						{@render cases(suggested(live.lookups))}
					</article>
				{/if}
			</div>

			{#if !fresh}
				<!-- The question's field floats over the end of the conversation, which fades out
				     under it. -->
				<div
					class="sticky bottom-0 z-10 mt-auto bg-linear-to-t from-background from-70% to-transparent px-(--pad) pt-8 pb-5"
				>
					{@render composer()}
				</div>
			{/if}
		{/snippet}
	</SplitView>
</div>
