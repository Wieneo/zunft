<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import HintButton from '#lib/components/HintButton.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { caseQuery } from '#lib/queries.js';
	import { followUp } from '#lib/cases.js';
	import { openNewTask } from '#lib/new-task.svelte.js';

	// The Auditor checked the case's finding again once its work was on the default branch, and it
	// still holds (D104): send it back to the Engineer with what the Auditor still sees, check
	// again after a change outside Zunft, or close the case. Sending it back is one press: the
	// task is written from the check, so nobody has to invent a title for "fix it again".
	let { caseId }: { caseId: string } = $props();

	const qc = useQueryClient();
	const query = createQuery(() => caseQuery(caseId));
	const c = $derived(query.data);
	const chk = $derived(c?.check);
	let closing = $state(false);
	let reason = $state('');
	let busy = $state(false);

	async function act(fn: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			await fn();
			for (const key of [['case', caseId], ['cases'], ['work-items'], ['runs'], ['findings']]) {
				void qc.invalidateQueries({ queryKey: key });
			}
			toast.success(done);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
	const recheck = () =>
		act(
			() => unwrap(api.POST('/api/cases/{id}/recheck', { params: { path: { id: caseId } } })),
			'The Auditor checks the finding again.'
		);
	const close = (e: SubmitEvent) => {
		e.preventDefault();
		return act(
			() =>
				unwrap(
					api.POST('/api/cases/{id}/close', { params: { path: { id: caseId } }, body: { reason } })
				),
			'Case closed.'
		);
	};
	// The follow-up task, written from the check. Without a task in the case to take the
	// repository from, the dialog opens instead.
	const next = $derived(c ? followUp(c) : null);
	const sendBack = () => {
		if (!c || !chk) return;
		if (!next) {
			openNewTask({
				role: 'engineer',
				caseId,
				caseTitle: c.title,
				repoName: c.finding?.repo,
				description: `The Auditor still sees the finding after the case's work: ${chk.reason}`
			});
			return;
		}
		return act(
			() =>
				unwrap(
					api.POST('/api/work-items', {
						body: { ...next, caseId, findingId: c.finding?.id, start: true }
					})
				),
			'Sent back. The Engineer has started.'
		);
	};
	const label = 'text-xs leading-4 font-semibold text-muted-foreground';
</script>

{#if c && chk}
	<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1 text-sm">
		<p class="text-[13px] leading-5 text-muted-foreground">
			<span class="font-medium text-foreground">
				The Auditor checked the finding again
			</span>{#if chk.finishedAt}, <Ago at={chk.finishedAt} />{/if}, and still sees it on the
			default branch.
		</p>
		<section class="flex flex-col gap-1">
			<h3 class={label}>What it still sees</h3>
			<p class="leading-6 whitespace-pre-wrap">{chk.reason}</p>
		</section>
		{#if chk.path}
			<section class="flex flex-col gap-1.5">
				<h3 class={label}>Where</h3>
				<span class="font-mono text-xs">{chk.path}:{chk.line}</span>
				<code class="rounded-lg bg-muted px-3 py-2 font-mono text-xs break-all">{chk.quote}</code>
			</section>
		{/if}

		<DecisionBar>
			{#snippet note()}
				{#if closing}
					Say why the case closes though the finding holds.
				{:else}
					The fix is merged and the finding is still there. Send it back to the Engineer with what
					the Auditor still sees, check again once something changed outside Zunft, or close the
					case.
				{/if}
			{/snippet}
			{#if closing}
				<form class="flex flex-[1_1_100%] flex-col gap-2" onsubmit={close}>
					<Textarea
						bind:value={reason}
						maxlength={1000}
						rows={2}
						aria-label="Why close it?"
						placeholder="Why close it? e.g. The rest is fixed by the gateway move next quarter."
					/>
					<div class="flex justify-end gap-2">
						<Button type="button" variant="ghost" onclick={() => (closing = false)}>Cancel</Button>
						<Button type="submit" variant="destructive" disabled={busy}>Close the case</Button>
					</div>
				</form>
			{:else}
				<Button variant="ghost" disabled={busy} onclick={() => (closing = true)}>
					Close the case
				</Button>
				<HintButton
					variant="outline"
					disabled={busy}
					hint="The Auditor reads the finding’s place on the default branch once more. For when something changed outside Zunft."
					onclick={recheck}
				>
					Check again
				</HintButton>
				<HintButton
					disabled={busy}
					hint="Starts the Engineer on a new task in this case, with what the Auditor still sees and where. Its change waits for your ack like any other."
					onclick={sendBack}
				>
					Send back to the Engineer
				</HintButton>
			{/if}
		</DecisionBar>
	</div>
{:else if query.isPending}
	<p class="px-(--pad,0px) py-4 text-sm text-muted-foreground">Loading…</p>
{/if}
