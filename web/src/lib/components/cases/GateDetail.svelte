<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import OutboxDetail from '#lib/components/OutboxDetail.svelte';
	import ReviewPost from '#lib/components/ReviewPost.svelte';
	import DependencyRequestDetail from '#lib/components/DependencyRequestDetail.svelte';
	import EngineerQuestionDetail from '#lib/components/EngineerQuestionDetail.svelte';
	import DesignView from '#lib/components/cases/DesignView.svelte';
	import HoldsDetail from '#lib/components/cases/HoldsDetail.svelte';
	import PullDetail from '#lib/components/cases/PullDetail.svelte';
	import type { CaseGate, Finding } from '#lib/api/client.js';
	import {
		dependencyRequestsQuery,
		designQuery,
		engineerQuestionsQuery,
		outboxQuery
	} from '#lib/queries.js';

	// One decision a case waits for, with what to decide it on: each kind keeps the component it
	// always had (the push and its diff, the review to post, the question, the dependencies). A
	// pushed change whose pull request a person opens (D124) is one too.
	// `keys` switches on a decision's shortcuts: only where one decision is on screen.
	let {
		gate,
		caseId,
		finding = null,
		keys = false
	}: { gate: CaseGate; caseId: string; finding?: Finding | null; keys?: boolean } = $props();

	const outbox = createQuery(() => ({
		...outboxQuery('pending'),
		enabled: gate.kind === 'ack' || gate.kind === 'fix' || gate.kind === 'post'
	}));
	const deps = createQuery(() => ({
		...dependencyRequestsQuery(),
		enabled: gate.kind === 'dependencies'
	}));
	const questions = createQuery(() => ({
		...engineerQuestionsQuery(),
		enabled: gate.kind === 'question'
	}));

	const design = createQuery(() => ({
		...designQuery(gate.id),
		enabled: gate.kind === 'design'
	}));

	const item = $derived((outbox.data ?? []).find((o) => o.id === gate.id));
	const dep = $derived((deps.data ?? []).find((d) => d.id === gate.id));
	const question = $derived((questions.data ?? []).find((q) => q.changeSetId === gate.id));
	const pending = $derived(
		(gate.kind === 'design' && design.isPending) ||
			outbox.isPending ||
			deps.isPending ||
			questions.isPending
	);
</script>

{#if gate.kind === 'holds'}
	<HoldsDetail {caseId} />
{:else if gate.kind === 'pull'}
	<PullDetail {gate} {caseId} />
{:else if gate.kind === 'design' && design.data}
	<DesignView design={design.data} />
{:else if (gate.kind === 'ack' || gate.kind === 'fix') && item}
	<OutboxDetail {item} {finding} {keys} />
{:else if gate.kind === 'post' && item}
	<ReviewPost {item} {keys} />
{:else if gate.kind === 'dependencies' && dep}
	<DependencyRequestDetail item={dep} {keys} />
{:else if gate.kind === 'question' && question}
	<EngineerQuestionDetail item={question} />
{:else if pending}
	<p class="p-6 text-muted-foreground">Loading…</p>
{:else}
	<p class="p-6 text-muted-foreground">Someone decided this meanwhile.</p>
{/if}
