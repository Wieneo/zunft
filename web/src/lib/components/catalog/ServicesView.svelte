<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import Boxes from '@lucide/svelte/icons/boxes';
	import SplitView from '#lib/components/SplitView.svelte';
	import { api, unwrap, type Service, type ServiceFact } from '#lib/api/client.js';
	import { servicesQuery } from '#lib/queries.js';
	import Segmented from '#lib/components/Segmented.svelte';
	import { reveal, rowClass } from '#lib/split.js';
	import { cn } from '#lib/utils.js';

	// The service catalog: each service and how it shows up elsewhere, every fact with where it
	// came from. Guesses wait for a decision; facts entered here are never overwritten. It is a
	// view of the repositories (D106) and fills the room its page leaves; `initial` names the
	// service to open, as a repository's page does for the ones that run from it.
	let { initial = null }: { initial?: string | null } = $props();

	const qc = useQueryClient();
	const services = createQuery(() => servicesQuery());
	let selectedName = $state<string | null>(untrack(() => initial));
	const list = $derived(services.data ?? []);

	// Search over names, teams, descriptions and every fact's value (workloads, images, owners…),
	// and filters for what's incomplete.
	let query = $state('');
	let only = $state('all');
	const active = (s: Service, kind: string) =>
		s.facts.some((f) => f.kind === kind && f.status === 'active');
	const filters: { value: string; label: string; test: (s: Service) => boolean }[] = [
		{ value: 'all', label: 'All', test: () => true },
		{
			value: 'guesses',
			label: 'With guesses',
			test: (s) => s.facts.some((f) => f.status === 'unconfirmed')
		},
		{ value: 'undeployed', label: 'Not deployed', test: (s) => !active(s, 'workload') },
		{ value: 'unowned', label: 'No owner', test: (s) => !s.team && !active(s, 'owner') }
	];
	const matches = (s: Service, q: string) =>
		!q ||
		[s.name, s.team, s.description, ...s.facts.map((f) => f.value)].some((v) =>
			v.toLowerCase().includes(q)
		);
	const searched = $derived(list.filter((s) => matches(s, query.trim().toLowerCase())));
	const shown = $derived(
		searched.filter((s) => (filters.find((f) => f.value === only) ?? filters[0]).test(s))
	);
	const selected = $derived(shown.find((s) => s.name === selectedName) ?? shown[0] ?? null);
	let detailEl: HTMLElement | undefined = $state();

	const kinds: { kind: ServiceFact['kind']; label: string }[] = [
		{ kind: 'owner', label: 'Owners' },
		{ kind: 'repo', label: 'Repositories' },
		{ kind: 'workload', label: 'Workloads' },
		{ kind: 'image', label: 'Images' },
		{ kind: 'chart', label: 'Helm charts' },
		{ kind: 'program', label: 'Programs' },
		{ kind: 'depends_on', label: 'Uses' },
		{ kind: 'alert_rule', label: 'Alert rules' }
	];
	const label = (k: string) => kinds.find((x) => x.kind === k)?.label ?? k;

	function summary(s: Service) {
		const count = (k: string) =>
			s.facts.filter((f) => f.kind === k && f.status === 'active').length;
		const parts = [];
		const n = (k: string, one: string, many: string) =>
			count(k) === 1 ? `1 ${one}` : `${count(k)} ${many}`;
		if (count('workload')) parts.push(n('workload', 'workload', 'workloads'));
		if (count('repo')) parts.push(n('repo', 'repository', 'repositories'));
		const owners = s.facts.filter((f) => f.kind === 'owner' && f.status === 'active');
		if (owners.length) parts.push(owners.map((o) => o.value).join(', '));
		return parts.join(' · ') || 'no confirmed facts';
	}

	function refresh() {
		void qc.invalidateQueries({ queryKey: ['services'] });
		void qc.invalidateQueries({ queryKey: ['service-facts'] });
		void qc.invalidateQueries({ queryKey: ['approvals-summary'] });
	}

	async function run(p: Promise<unknown>, done: string) {
		try {
			await p;
			toast.success(done);
			refresh();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	const decide = (f: ServiceFact, confirm: boolean) =>
		run(
			unwrap(
				api.POST('/api/service-facts/{id}/decide', {
					params: { path: { id: f.id } },
					body: { confirm }
				})
			),
			confirm ? 'Confirmed.' : 'Rejected; it stays rejected when the Indexer reports it again.'
		);
	const remove = (f: ServiceFact) =>
		run(
			unwrap(api.DELETE('/api/service-facts/{id}', { params: { path: { id: f.id } } })),
			'Removed.'
		);

	// Adding a fact, and editing team, tier and description.
	let fact = $state<{ kind: ServiceFact['kind']; value: string }>({ kind: 'owner', value: '' });
	let editing = $state(false);
	let edit = $state({ team: '', tier: '', description: '' });

	function startEdit(s: Service) {
		edit = { team: s.team, tier: s.tier ? String(s.tier) : '', description: s.description };
		editing = true;
	}

	async function addFact(e: SubmitEvent, s: Service) {
		e.preventDefault();
		await run(
			unwrap(api.POST('/api/service-facts', { body: { service: s.name, ...fact } })),
			'Added.'
		);
		fact.value = '';
	}

	async function save(e: SubmitEvent, s: Service) {
		e.preventDefault();
		await run(
			unwrap(
				api.PATCH('/api/services/{name}', {
					params: { path: { name: s.name } },
					body: {
						team: edit.team,
						description: edit.description,
						tier: edit.tier ? Number(edit.tier) : undefined
					}
				})
			),
			'Saved.'
		);
		editing = false;
	}

	const chip = 'inline-flex items-center rounded-full border px-2 py-0.5 text-xs';
	const origin = {
		agent: 'found by the Indexer',
		rule: 'found by a rule',
		guess: 'a guess',
		human: 'entered by hand'
	};
</script>

{#if services.isPending}
	<p class="px-(--gx) py-5 text-sm text-muted-foreground" aria-busy="true">Loading the services…</p>
{:else if list.length === 0}
	<Empty.Root class="m-(--gx) rounded-xl border border-dashed">
		<Empty.Header>
			<Empty.Media variant="icon"><Boxes /></Empty.Media>
			<Empty.Title>No services yet</Empty.Title>
			<Empty.Description>
				The Indexer reports each repository's services when it summarises it: workloads, images,
				charts, owners, dependencies and alert rules. Add a repository first.
			</Empty.Description>
		</Empty.Header>
	</Empty.Root>
{:else}
	<div class="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b px-(--gx) py-2">
		<Input
			type="search"
			bind:value={query}
			placeholder="Find a service, workload, image or owner"
			aria-label="Find a service"
			class="h-8 w-72 max-w-full text-[13px]"
		/>
		<Segmented
			label="Show"
			value={only}
			onchange={(v) => (only = v)}
			items={filters.map((f) => ({
				id: f.value,
				label: f.label,
				count: searched.filter(f.test).length
			}))}
		/>
	</div>
	<SplitView label="Services" bind:detailElement={detailEl} listWidth="26rem">
		{#snippet list()}
			{#each shown as s (s.id)}
				<button
					type="button"
					class={rowClass(selected?.id === s.id)}
					onclick={() => {
						selectedName = s.name;
						editing = false;
						void tick().then(() => reveal(detailEl));
					}}
				>
					<span class="flex items-center gap-2 text-sm font-medium">
						<span class="truncate font-mono">{s.name}</span>
						{#if s.unconfirmed}<span class={cn(chip, 'text-muted-foreground')}>
								unconfirmed
							</span>{/if}
					</span>
					<span class="truncate text-xs text-muted-foreground">{summary(s)}</span>
				</button>
			{:else}
				<p class="px-(--gx) py-3 text-sm text-muted-foreground">No service matches.</p>
			{/each}
		{/snippet}
		{#snippet detail()}
			{#if selected}
				{@const s = selected}
				<header class="sticky top-0 z-10 border-b bg-background/95 px-7 py-4 backdrop-blur">
					<div class="flex flex-wrap items-start justify-between gap-3">
						<h2 class="min-w-0 font-mono text-lg font-semibold">{s.name}</h2>
						<Button variant="outline" onclick={() => (editing ? (editing = false) : startEdit(s))}>
							{editing ? 'Cancel' : 'Edit'}
						</Button>
					</div>
					<div class="mt-2 flex flex-wrap items-center gap-1.5">
						{#if s.team}<span class={chip}>team {s.team}</span>{/if}
						{#if s.tier}<span class={chip}>tier {s.tier}</span>{/if}
						{#if s.unconfirmed}
							<span class={cn(chip, 'text-muted-foreground')}>
								only guesses so far; confirm one to make it a service
							</span>
						{/if}
					</div>
					{#if s.description && !editing}
						<p class="mt-2 text-sm text-muted-foreground">{s.description}</p>
					{/if}
					{#if editing}
						<form class="mt-3 grid gap-2 sm:grid-cols-[1fr_6rem]" onsubmit={(e) => save(e, s)}>
							<Input bind:value={edit.team} placeholder="Team" aria-label="Team" maxlength={100} />
							<Input
								bind:value={edit.tier}
								placeholder="Tier"
								aria-label="Tier (1 to 3)"
								inputmode="numeric"
								pattern="[1-3]?"
							/>
							<Textarea
								bind:value={edit.description}
								rows={2}
								maxlength={2000}
								placeholder="What it does, in a sentence or two"
								aria-label="Description"
								class="sm:col-span-2"
							/>
							<Button type="submit" class="justify-self-start">Save</Button>
						</form>
					{/if}
				</header>
				<div class="flex flex-col gap-5 px-7 py-5 text-sm">
					{#each kinds as k (k.kind)}
						{@const facts = s.facts.filter((f) => f.kind === k.kind)}
						{#if facts.length}
							<div>
								<h3 class="mb-1.5 font-medium text-muted-foreground">{k.label}</h3>
								<ul class="flex flex-col divide-y rounded-lg border">
									{#each facts as f (f.id)}
										<li
											class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-3 py-2"
										>
											<span class="min-w-0">
												<span class="font-mono text-xs break-all">{f.value}</span>
												<span class="block text-xs text-muted-foreground">
													{f.status === 'unconfirmed' ? 'Unconfirmed: ' : ''}{origin[
														f.origin
													]}{f.path
														? ` · ${f.repo}:${f.path}`
														: f.repo
															? ` · ${f.repo}`
															: ''}{f.commit ? ` @ ${f.commit.slice(0, 8)}` : ''}
												</span>
											</span>
											{#if f.status === 'unconfirmed'}
												<span class="flex gap-1.5">
													<Button size="sm" variant="outline" onclick={() => decide(f, false)}>
														Reject
													</Button>
													<Button size="sm" onclick={() => decide(f, true)}>Confirm</Button>
												</span>
											{:else if f.origin === 'agent' && f.status === 'active'}
												<Button size="sm" variant="ghost" onclick={() => decide(f, false)}>
													Reject
												</Button>
											{:else if f.origin === 'human'}
												<Button size="sm" variant="ghost" onclick={() => remove(f)}>Remove</Button>
											{/if}
										</li>
									{/each}
								</ul>
							</div>
						{/if}
					{/each}
					<form
						class="flex flex-wrap items-center gap-2 border-t pt-4"
						onsubmit={(e) => addFact(e, s)}
					>
						<span class="text-muted-foreground">Add</span>
						<Select.Root type="single" bind:value={fact.kind}>
							<Select.Trigger class="w-40" aria-label="Kind">{label(fact.kind)}</Select.Trigger>
							<Select.Content>
								{#each kinds as k (k.kind)}
									<Select.Item value={k.kind} label={k.label}>{k.label}</Select.Item>
								{/each}
							</Select.Content>
						</Select.Root>
						<Input
							bind:value={fact.value}
							required
							maxlength={300}
							class="min-w-48 flex-1"
							placeholder={fact.kind === 'owner'
								? '@org/team'
								: fact.kind === 'depends_on'
									? 'another service'
									: 'value'}
							aria-label="Value"
						/>
						<Button type="submit" variant="outline">Add</Button>
					</form>
				</div>
			{/if}
		{/snippet}
	</SplitView>
{/if}
