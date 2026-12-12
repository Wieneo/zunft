<script lang="ts">
	import GitBranch from '@lucide/svelte/icons/git-branch';
	import AgentBadge from '#lib/components/AgentBadge.svelte';

	// Whose stage it is, as a mark: the agent's badge, or for a stage no agent works in (Ship and
	// Post are Zunft's push and GitHub's turn) a branch on ink. So a row or a heading about a stage
	// always starts with a mark, also when it is stuck in Ship.
	let { role }: { role: string } = $props();

	const agents = ['indexer', 'auditor', 'architect', 'engineer', 'qa', 'compactor'];
</script>

{#if agents.includes(role)}
	<AgentBadge {role} size="sm" />
{:else}
	<span
		class="grid size-7 shrink-0 place-items-center rounded-lg bg-foreground text-background"
		aria-hidden="true"
	>
		<GitBranch class="size-4" strokeWidth={2.2} />
	</span>
{/if}
