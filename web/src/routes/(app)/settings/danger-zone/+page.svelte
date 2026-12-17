<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { casesQuery } from '#lib/queries.js';

	// The Danger zone: changes that end work. The reset deletes every open case — its tickets,
	// change sets, runs, waits-for-people, reviews, designs — so Zunft starts the findings over.
	// Findings themselves stay: the fixer (D95) makes a fresh case for the still-eligible ones.
	const confirmText = 'reset all open cases';

	const qc = useQueryClient();
	const cases = createQuery(() => casesQuery());
	const open = $derived((cases.data ?? []).filter((c) => c.status === 'open'));
	const count = $derived(open.length);

	let typing = $state('');
	let busy = $state(false);

	async function reset(e: SubmitEvent) {
		e.preventDefault();
		if (typing !== confirmText || count === 0) return;
		busy = true;
		try {
			const res = await unwrap(api.POST('/api/cases/reset-open', { body: { confirm: typing } }));
			toast.success(`${res.deleted} ${res.deleted === 1 ? 'case' : 'cases'} deleted.`);
			typing = '';
			void qc.invalidateQueries({ queryKey: ['cases'] });
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

<PageHeader title="Danger zone" description="Actions a whole team should only do on purpose." />

<div class="max-w-2xl">
	<Card.Root>
		<Card.Header>
			<Card.Title>Start the open cases over</Card.Title>
			<Card.Description>
				Deletes all {count} open cases and everything they hold — their tickets, change sets, runs, decisions,
				reviews, designs and finding checks. Findings are left exactly as they are, and Zunft then makes
				a fresh case for each finding it may fix on its own. Work you asked for by hand, and reviews of
				pull requests, are not re-created. Nothing you already resolved or closed is touched.
			</Card.Description>
		</Card.Header>
		<Card.Content>
			<form class="flex flex-col gap-4" onsubmit={reset}>
				<div class="flex flex-col gap-2">
					<Label for="reset-confirm">
						Type <span class="font-mono">{confirmText}</span> to confirm
					</Label>
					<Input
						id="reset-confirm"
						bind:value={typing}
						autocomplete="off"
						placeholder={confirmText}
						class="font-mono"
					/>
				</div>
				<Button
					type="submit"
					variant="destructive"
					class="self-start"
					disabled={typing !== confirmText || count === 0 || busy}
				>
					{busy ? 'Deleting…' : `Delete all ${count} open cases`}
				</Button>
			</form>
		</Card.Content>
	</Card.Root>
</div>
