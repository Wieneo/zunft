<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Copy from '@lucide/svelte/icons/copy';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { api, unwrap, type Consult } from '#lib/api/client.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import { consultStatus, draftedBy } from '#lib/consults.js';
	import { cn } from '#lib/utils.js';

	// One consult (egress.md): the exact outbound text, the checks, and what an engineer can do
	// with it in its current state, on the bar below. With `keys`, `a` approves and `r` rejects:
	// only where one decision is on screen.
	let { item, keys = false }: { item: Consult; keys?: boolean } = $props();
	const qc = useQueryClient();
	let busy = $state(false);
	let mode = $state<'none' | 'edit' | 'answer' | 'reject'>('none');
	let text = $state('');
	let answer = $state('');
	let model = $state('');
	let reason = $state('');
	const open = $derived(item.status === 'blocked' || item.status === 'waiting');

	async function run(p: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			await p();
			toast.success(done);
			mode = 'none';
			void qc.invalidateQueries({ queryKey: ['consults'] });
			void qc.invalidateQueries({ queryKey: ['approvals-summary'] });
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
	const path = $derived({ params: { path: { id: item.id } } });

	const approve = () =>
		run(
			() => unwrap(api.POST('/api/consults/{id}/approve', path)),
			'Approved. Copy the question and send it to the model.'
		);
	const withdraw = () =>
		run(() => unwrap(api.POST('/api/consults/{id}/withdraw', path)), 'Withdrawn.');
	const save = () =>
		run(
			() => unwrap(api.PATCH('/api/consults/{id}', { ...path, body: { question: text } })),
			'Saved; the checks ran again.'
		);
	const reject = () =>
		run(
			() => unwrap(api.POST('/api/consults/{id}/reject', { ...path, body: { reason } })),
			'Rejected.'
		);
	const record = () =>
		run(
			() =>
				unwrap(
					api.POST('/api/consults/{id}/answer', {
						...path,
						body: { answer, model: item.status === 'approved' ? model : '' }
					})
				),
			'Answer recorded.'
		);

	async function copy() {
		try {
			await navigator.clipboard.writeText(item.question);
			toast.success('Question copied. Paste it into the model unchanged.');
		} catch {
			toast.error('Copy failed; select the text instead.');
		}
	}

	function start(m: typeof mode) {
		mode = mode === m ? 'none' : m;
		text = item.question;
		answer = '';
		reason = '';
	}

	const s = $derived(consultStatus[item.status]);

	function onkeydown(e: KeyboardEvent) {
		if (!keys || busy || mode !== 'none' || e.metaKey || e.ctrlKey || e.altKey) return;
		const t = e.target as HTMLElement;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		if (e.key === 'a' && item.status === 'waiting') {
			e.preventDefault();
			void approve();
		} else if (e.key === 'r' && open) {
			e.preventDefault();
			start('reject');
		}
	}
	const tone: Record<string, string> = {
		blocked: 'text-destructive',
		waiting: 'text-warning',
		approved: 'text-warning'
	};
	const label = 'text-xs leading-4 font-semibold text-muted-foreground';
</script>

<svelte:window {onkeydown} />

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-6 text-sm">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<span class={cn('font-semibold', tone[item.status] ?? 'text-foreground')}>{s.label}</span>
		· drafted by {draftedBy(item)}, <Ago at={item.createdAt} />
	</p>

	<section class="flex flex-col gap-1">
		<h3 class={label}>
			{item.status === 'approved' || item.status === 'answered'
				? 'The question, as approved'
				: 'The question, as it would leave'}
		</h3>
		<p class="text-base leading-7 font-medium whitespace-pre-wrap">{item.question}</p>
	</section>

	{#if item.context}
		<section class="flex flex-col gap-1">
			<h3 class={label}>Context, for the team; never sent</h3>
			<p class="leading-6 whitespace-pre-wrap">{item.context}</p>
		</section>
	{/if}

	{#if item.status === 'answered'}
		<section class="flex flex-col gap-1">
			<h3 class={label}>
				{item.answerModel
					? `Answer from ${item.answerModel}, pasted by ${item.answeredBy}`
					: `Answer from ${item.answeredBy}`}
			</h3>
			{#if item.answerModel}
				<p class="text-xs text-warning">
					An external model's answer is untrusted input: check it against our own context before
					using it.
				</p>
			{/if}
			<p class="leading-6 whitespace-pre-wrap">{item.answer}</p>
		</section>
	{/if}

	<section class="flex flex-col gap-1">
		<h3 class={label}>Automatic checks</h3>
		<ul class="flex flex-col border-t border-border/60">
			{#each item.checks.checks as c (c.name)}
				<li class="flex items-start gap-2 border-b border-border/60 py-2">
					{#if c.ok}
						<Check class="mt-0.5 size-4 shrink-0 text-success" aria-label="passed" />
					{:else}
						<X class="mt-0.5 size-4 shrink-0 text-destructive" aria-label="failed" />
					{/if}
					<span class="min-w-0">
						<span class={cn(!c.ok && 'font-semibold')}>{c.name}</span>
						{#if c.detail}<span class="block text-muted-foreground">{c.detail}</span>{/if}
					</span>
				</li>
			{/each}
		</ul>
	</section>

	{#if item.status === 'approved'}
		<p class="text-[13px] leading-5 text-muted-foreground">
			Approved by {item.approvedBy}{#if item.approvedAt}, <Ago at={item.approvedAt} />{/if}.
		</p>
	{:else if item.status === 'rejected' || item.status === 'withdrawn'}
		<p class="text-[13px] leading-5 text-muted-foreground">
			{item.status === 'rejected' ? `Rejected by ${item.decidedBy}` : 'Withdrawn'}{item.reason
				? `: ${item.reason}`
				: '.'}
		</p>
	{/if}

	{#if open || item.status === 'approved'}
		<DecisionBar>
			{#snippet note()}
				{#if mode === 'edit'}
					The checks run again on what you save.
				{:else if mode === 'reject'}
					Say why not. The agent that drafted it reads the reason.
				{:else if mode === 'answer'}
					{item.status === 'approved'
						? "Paste the model's answer with the model's name."
						: 'Your answer; nothing leaves Zunft.'}
				{:else if item.status === 'approved'}
					Send exactly this question to the model from your own seat, then paste its answer here.
				{:else if item.status === 'blocked'}
					The checks blocked it, so it can't be approved as it is: change the question, answer it
					yourself, or reject it.
				{:else}
					Approving lets you send exactly this text to an external model. Zunft sends nothing by
					itself.
				{/if}
			{/snippet}
			{#if mode === 'edit'}
				<form
					class="flex flex-[1_1_100%] flex-col gap-2"
					onsubmit={(e) => {
						e.preventDefault();
						void save();
					}}
				>
					<Textarea bind:value={text} rows={6} maxlength={4000} aria-label="Question" />
					<div class="flex justify-end gap-2">
						<Button type="button" variant="ghost" onclick={() => (mode = 'none')}>Cancel</Button>
						<Button type="submit" disabled={busy || !text.trim()}>Save and check</Button>
					</div>
				</form>
			{:else if mode === 'reject'}
				<form
					class="flex flex-[1_1_100%] flex-col gap-2"
					onsubmit={(e) => {
						e.preventDefault();
						void reject();
					}}
				>
					<Textarea
						bind:value={reason}
						rows={2}
						maxlength={1000}
						required
						aria-label="Reason"
						placeholder="Why not? e.g. It describes our architecture; ask it more generally."
					/>
					<div class="flex justify-end gap-2">
						<Button type="button" variant="ghost" onclick={() => (mode = 'none')}>Cancel</Button>
						<Button type="submit" variant="destructive" disabled={busy || !reason.trim()}>
							Reject
						</Button>
					</div>
				</form>
			{:else if mode === 'answer'}
				<form
					class="flex flex-[1_1_100%] flex-col gap-2"
					onsubmit={(e) => {
						e.preventDefault();
						void record();
					}}
				>
					{#if item.status === 'approved'}
						<Input
							bind:value={model}
							required
							maxlength={100}
							aria-label="Model"
							placeholder="Which model answered, e.g. Claude Opus 5.5"
						/>
					{/if}
					<Textarea
						bind:value={answer}
						rows={8}
						maxlength={50000}
						required
						aria-label="Answer"
						placeholder={item.status === 'approved'
							? "Paste the model's answer"
							: 'Your answer; nothing leaves Zunft'}
					/>
					<div class="flex justify-end gap-2">
						<Button type="button" variant="ghost" onclick={() => (mode = 'none')}>Cancel</Button>
						<Button
							type="submit"
							disabled={busy || !answer.trim() || (item.status === 'approved' && !model.trim())}
						>
							Record answer
						</Button>
					</div>
				</form>
			{:else if open}
				{#if item.mine}
					<Button variant="ghost" disabled={busy} onclick={withdraw}>Withdraw</Button>
				{/if}
				<Button variant="outline" disabled={busy} onclick={() => start('reject')}>
					Reject
					{#if keys}<kbd class="kbd">R</kbd>{/if}
				</Button>
				<Button variant="outline" disabled={busy} onclick={() => start('edit')}>Edit</Button>
				<Button
					variant={item.status === 'waiting' ? 'outline' : 'default'}
					disabled={busy}
					onclick={() => start('answer')}
				>
					Answer it yourself
				</Button>
				{#if item.status === 'waiting'}
					<Button disabled={busy} onclick={approve}>
						Approve
						{#if keys}<kbd class="kbd border-white/40 bg-transparent text-primary-foreground">
								A
							</kbd>{/if}
					</Button>
				{/if}
			{:else}
				<Button variant="outline" onclick={copy}><Copy />Copy question</Button>
				<Button disabled={busy} onclick={() => start('answer')}>Paste the answer</Button>
			{/if}
		</DecisionBar>
	{/if}
</div>
