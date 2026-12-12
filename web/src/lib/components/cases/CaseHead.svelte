<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { Case } from '#lib/api/client.js';
	import Head from '#lib/components/Head.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import { caseOrigin } from '#lib/cases.js';

	// The head of a case: a line above the title, the title, then where the case stands and where
	// it comes from. A case's page and the case in Work both open with it; only the title's size
	// differs (`as`: h1 on the page, h2 in a pane).
	let {
		c,
		as = 'h1',
		kicker,
		actions
	}: { c: Case; as?: 'h1' | 'h2'; kicker?: Snippet; actions?: Snippet } = $props();

	const standing = $derived({
		text: c.status === 'closed' ? 'Closed' : c.state === 'done' ? 'Done' : c.summary,
		state: c.state
	});
</script>

<Head title={c.title} {as} {standing} {kicker} {actions}>
	{#snippet meta()}
		{c.repos.join(', ') || 'no repository yet'} · {caseOrigin(c)} · opened <Ago at={c.createdAt} />
	{/snippet}
</Head>
