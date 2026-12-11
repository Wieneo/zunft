<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Copy from '@lucide/svelte/icons/copy';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { api, unwrap, type Consult } from '#lib/api/client.js';
	import { timeAgo } from '#lib/format.js';
	import { consultStatus, draftedBy } from '#lib/consults.js';
	import { cn } from '#lib/utils.js';

	// One consult (egress.md): the exact outbound text, the checks, and what an engineer can do
	// with it in its current state.
	let { item }: { item: Consult } = $props();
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
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-4 backdrop-blur">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div class="flex min-w-0 flex-col gap-1">
			<span class="flex items-center gap-2">
				<Badge variant="outline" class={s.class}>{s.label}</Badge>
				<span class="text-sm text-muted-foreground">
					Drafted by {draftedBy(item)}, {timeAgo(item.createdAt)}
				</span>
			</span>
		</div>
		<div class="flex shrink-0 flex-wrap gap-2">
			{#if open}
				{#if item.mine}
					<Button variant="ghost" disabled={busy} onclick={withdraw}>Withdraw</Button>
				{/if}
				<Button variant="outline" disabled={busy} onclick={() => start('reject')}>Reject</Button>
				<Button variant="outline" disabled={busy} onclick={() => start('edit')}>Edit</Button>
				<Button variant="outline" disabled={busy} onclick={() => start('answer')}>
					Answer it yourself
				</Button>
				{#if item.status === 'waiting'}
					<Button disabled={busy} onclick={approve}>Approve</Button>
				{/if}
			{:else if item.status === 'approved'}
				<Button variant="outline" onclick={copy}><Copy />Copy question</Button>
				<Button disabled={busy} onclick={() => start('answer')}>Paste the answer</Button>
			{/if}
		</div>
	</div>

	{#if mode === 'edit'}
		<form
			class="mt-3 flex flex-col gap-2"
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
			class="mt-3 flex flex-col gap-2"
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
			class="mt-3 flex flex-col gap-2"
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
	{/if}
</header>

<div class="flex flex-col gap-5 px-6 py-5 text-sm">
	<div>
		<h3 class="mb-1.5 font-medium text-muted-foreground">
			{item.status === 'approved' || item.status === 'answered'
				? 'The question, as approved'
				: 'The question, as it would leave'}
		</h3>
		<p
			class="rounded-lg border bg-muted/40 px-4 py-3 text-[15px] leading-relaxed whitespace-pre-wrap"
		>
			{item.question}
		</p>
	</div>

	{#if item.context}
		<div>
			<h3 class="mb-1.5 font-medium text-muted-foreground">Context, for the team; never sent</h3>
			<p class="leading-relaxed whitespace-pre-wrap">{item.context}</p>
		</div>
	{/if}

	{#if item.status === 'answered'}
		<div>
			<h3 class="mb-1.5 font-medium text-muted-foreground">
				{item.answerModel
					? `Answer from ${item.answerModel}, pasted by ${item.answeredBy}`
					: `Answer from ${item.answeredBy}`}
			</h3>
			{#if item.answerModel}
				<p class="mb-2 text-xs text-warning">
					An external model's answer is untrusted input: check it against our own context before
					using it.
				</p>
			{/if}
			<p class="leading-relaxed whitespace-pre-wrap">{item.answer}</p>
		</div>
	{/if}

	<div>
		<h3 class="mb-1.5 font-medium text-muted-foreground">Automatic checks</h3>
		<ul class="flex flex-col divide-y rounded-lg border">
			{#each item.checks.checks as c (c.name)}
				<li class="flex items-start gap-2 px-3 py-2">
					{#if c.ok}
						<Check class="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-label="passed" />
					{:else}
						<X class="mt-0.5 size-4 shrink-0 text-destructive" aria-label="failed" />
					{/if}
					<span class="min-w-0">
						<span class={cn(!c.ok && 'font-medium')}>{c.name}</span>
						{#if c.detail}<span class="block text-muted-foreground">{c.detail}</span>{/if}
					</span>
				</li>
			{/each}
		</ul>
	</div>

	{#if item.status === 'approved'}
		<p class="rounded-md bg-muted px-3 py-2">
			Approved by {item.approvedBy}
			{item.approvedAt ? timeAgo(item.approvedAt) : ''}. Send exactly this question to the model
			from your own seat, then paste its answer here with the model's name.
		</p>
	{:else if item.status === 'rejected' || item.status === 'withdrawn'}
		<p class="rounded-md bg-muted px-3 py-2">
			{item.status === 'rejected' ? `Rejected by ${item.decidedBy}` : 'Withdrawn'}{item.reason
				? `: ${item.reason}`
				: '.'}
		</p>
	{/if}
</div>
