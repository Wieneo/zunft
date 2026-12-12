<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Sheet from '#lib/components/ui/sheet/index.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import { api, unwrap, type JiraHit, type JiraProject } from '#lib/api/client.js';
	import { jiraProjectsQuery } from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Jira projects Zunft reads issues from (step 9d): the worker polls them every 5 minutes;
	// agents search the issues over MCP, and engineers here.
	const qc = useQueryClient();
	const projects = createQuery(() => jiraProjectsQuery());

	const host = (u: string) => {
		try {
			return new URL(u).host;
		} catch {
			return u;
		}
	};

	// Connecting a project.
	let adding = $state(false);
	let busy = $state(false);
	// Finished issues are read for knowledge from a date on; by default the last year (D78).
	const daysAgo = (n: number) => new Date(Date.now() - n * 864e5).toISOString().slice(0, 10);
	const isoDate = (d: string) => (d ? `${d}T00:00:00Z` : null);
	const empty = () => ({ url: '', key: '', token: '', learnFrom: daysAgo(365) });
	let form = $state(empty());

	async function add(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			await unwrap(
				api.POST('/api/jira/projects', {
					body: {
						url: form.url,
						key: form.key,
						token: form.token,
						learnFrom: isoDate(form.learnFrom) ?? undefined
					}
				})
			);
			adding = false;
			form = empty();
			refresh();
			toast.success('Project connected. The worker reads its issues now.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	// Replacing a project's token, and changing which finished issues are read for knowledge.
	let editing = $state<JiraProject | null>(null);
	let token = $state('');
	let learnFrom = $state('');

	function startEdit(p: JiraProject) {
		editing = p;
		token = '';
		learnFrom = p.learnFrom ? p.learnFrom.slice(0, 10) : '';
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!editing) return;
		busy = true;
		try {
			await unwrap(
				api.PATCH('/api/jira/projects/{id}', {
					params: { path: { id: editing.id } },
					body: {
						token: token.trim() ? token : undefined,
						setLearnFrom: true,
						learnFrom: isoDate(learnFrom)
					}
				})
			);
			editing = null;
			token = '';
			refresh();
			toast.success('Project saved.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	let removing = $state<JiraProject | null>(null);

	async function remove() {
		if (!removing) return;
		busy = true;
		try {
			await unwrap(
				api.DELETE('/api/jira/projects/{id}', { params: { path: { id: removing.id } } })
			);
			removing = null;
			refresh();
			toast.success('Project disconnected; its issues are gone from Zunft.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	async function syncNow(p: JiraProject) {
		try {
			await unwrap(api.POST('/api/jira/projects/{id}/sync', { params: { path: { id: p.id } } }));
			toast.success(`Reading ${p.key}.`);
			setTimeout(refresh, 3000);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	const learnHelp =
		'The internal model reads each finished issue and proposes what is worth keeping as team memory; engineers confirm each fact in Knowledge › To review. Empty: none. An earlier date reads older issues too.';

	function refresh() {
		void qc.invalidateQueries({ queryKey: ['jira-projects'] });
		void qc.invalidateQueries({ queryKey: ['jira-issues'] });
		void qc.invalidateQueries({ queryKey: ['internal-names'] });
	}

	// Searching the issues: as Zunft keeps them, which is what agents read.
	let query = $state('');
	let debounced = $state('');
	let timer: ReturnType<typeof setTimeout> | undefined;
	$effect(() => {
		const q = query;
		clearTimeout(timer);
		timer = setTimeout(() => (debounced = q.trim()), 250);
	});
	const issues = createQuery(() => ({
		queryKey: ['jira-issues', debounced],
		queryFn: () => unwrap(api.GET('/api/jira/issues', { params: { query: { q: debounced } } })),
		enabled: (projects.data ?? []).length > 0
	}));

	let openKey = $state<string | null>(null);
	const issue = createQuery(() => ({
		queryKey: ['jira-issue', openKey],
		queryFn: () =>
			unwrap(api.GET('/api/jira/issues/{key}', { params: { path: { key: openKey ?? '' } } })),
		enabled: openKey !== null
	}));

	const category: Record<string, string> = {
		new: 'border-border text-muted-foreground',
		indeterminate: 'border-primary/40 bg-primary/10 text-primary',
		done: 'border-transparent bg-muted text-muted-foreground'
	};
	const day = (s: string) => new Date(s).toLocaleDateString();
	function knowledge(p: JiraProject) {
		if (!p.learnFrom) return 'Knowledge: off';
		const l = p.learn;
		return `Knowledge from issues finished since ${day(p.learnFrom)}: ${l.read} of ${l.finished} read, ${l.proposed} ${l.proposed === 1 ? 'fact' : 'facts'} proposed`;
	}
	const when = (h: JiraHit) =>
		h.resolved ? `resolved ${timeAgo(h.resolved)}` : `updated ${timeAgo(h.updated)}`;
</script>

<PageHeader
	title="Jira"
	description="Jira projects Zunft reads issues from. Agents search them while they work; nothing is written to Jira."
/>

<div class="flex flex-col gap-5">
	<Card.Root>
		<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-3">
			<div class="flex min-w-0 flex-col gap-1.5">
				<Card.Title>Projects</Card.Title>
				<Card.Description>
					The worker reads each project's issues every 5 minutes, and all of them once a day to drop
					deleted and moved ones.
				</Card.Description>
			</div>
			<Button onclick={() => (adding = true)}>Connect a project</Button>
		</Card.Header>
		{#if (projects.data ?? []).length}
			<Card.Content>
				<ul class="flex flex-col divide-y rounded-lg border">
					{#each projects.data ?? [] as p (p.id)}
						<li class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-3">
							<div class="flex min-w-0 flex-col gap-0.5">
								<span class="font-medium">
									<span class="font-mono">{p.key}</span>{p.name ? ` · ${p.name}` : ''}
									<span class="font-normal text-muted-foreground">on {host(p.url)}</span>
								</span>
								<span class="text-xs text-muted-foreground">
									{p.issues}
									{p.issues === 1 ? 'issue' : 'issues'}, {p.done} done · token {p.tokenHint ||
										'set'}
									{#if p.components.length}· components {p.components.join(', ')}{/if}
								</span>
								<span class="text-xs text-muted-foreground">{knowledge(p)}</span>
								<span
									class={cn('text-xs', p.syncError ? 'text-destructive' : 'text-muted-foreground')}
								>
									{#if p.syncError}
										Reading failed: {p.syncError}
									{:else if p.syncedAt}
										Read {timeAgo(p.syncedAt)}
									{:else}
										Reading…
									{/if}
								</span>
							</div>
							<div class="flex shrink-0 gap-1">
								<Button size="sm" variant="ghost" onclick={() => syncNow(p)}>Read now</Button>
								<Button size="sm" variant="ghost" onclick={() => startEdit(p)}>Edit</Button>
								<Button
									size="sm"
									variant="ghost"
									class="text-destructive"
									onclick={() => (removing = p)}
								>
									Disconnect
								</Button>
							</div>
						</li>
					{/each}
				</ul>
			</Card.Content>
		{/if}
	</Card.Root>

	{#if (projects.data ?? []).length}
		<Card.Root>
			<Card.Header>
				<Card.Title>Issues</Card.Title>
				<Card.Description>
					What agents find with <span class="font-mono">search_jira</span>: summary, description and
					comments, best matches first; or an issue's key.
				</Card.Description>
			</Card.Header>
			<Card.Content class="flex flex-col gap-3">
				<Input
					id="jira-search"
					bind:value={query}
					placeholder="e.g. ledger timeouts, invoice rounding, PAY-101"
					aria-label="Search issues"
				/>
				{#if issues.isPending}
					<p class="text-sm text-muted-foreground">Loading…</p>
				{:else if (issues.data ?? []).length === 0}
					<p class="text-sm text-muted-foreground">
						{debounced ? 'No issue matches.' : 'No issues yet.'}
					</p>
				{:else}
					<ul class="flex flex-col divide-y rounded-lg border">
						{#each issues.data ?? [] as h (h.key)}
							<li>
								<button
									type="button"
									class="flex w-full flex-col gap-1 px-4 py-2.5 text-left hover:bg-muted/50"
									onclick={() => (openKey = h.key)}
								>
									<span class="flex flex-wrap items-baseline gap-x-2 gap-y-1">
										<span class="font-mono text-sm font-medium">{h.key}</span>
										<span class="min-w-0 text-sm">{h.summary}</span>
									</span>
									<span class="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
										<Badge variant="outline" class={cn('font-normal', category[h.statusCategory])}>
											{h.status}
										</Badge>
										{h.type} · {when(h)}
									</span>
									{#if h.snippet}
										<span class="line-clamp-2 text-xs text-muted-foreground">…{h.snippet}…</span>
									{/if}
								</button>
							</li>
						{/each}
					</ul>
				{/if}
			</Card.Content>
		</Card.Root>
	{/if}
</div>

<Sheet.Root open={openKey !== null} onOpenChange={(open) => !open && (openKey = null)}>
	<Sheet.Content class="w-full overflow-y-auto sm:max-w-xl">
		{#if issue.data}
			{@const is = issue.data}
			<Sheet.Header>
				<Sheet.Title class="flex flex-col gap-1">
					<span class="font-mono text-sm text-muted-foreground">{is.key}</span>
					<span>{is.summary}</span>
				</Sheet.Title>
				<Sheet.Description class="flex flex-wrap items-center gap-2">
					<Badge variant="outline" class={cn('font-normal', category[is.statusCategory])}>
						{is.status}{is.resolution && is.resolution !== is.status ? ` · ${is.resolution}` : ''}
					</Badge>
					{is.type}{is.priority ? ` · ${is.priority}` : ''} · created {day(is.created)}{is.resolved
						? ` · resolved ${day(is.resolved)}`
						: ''}
				</Sheet.Description>
			</Sheet.Header>
			<div class="flex flex-col gap-5 px-4 pb-6 text-sm">
				<a
					href={is.url}
					target="_blank"
					rel="external noopener noreferrer"
					class="inline-flex items-center gap-1 text-primary underline"
				>
					Open in Jira <ExternalLink class="size-3.5" aria-hidden="true" />
				</a>
				<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
					{#if is.components.length}<dt class="text-muted-foreground">Components</dt>
						<dd>{is.components.join(', ')}</dd>{/if}
					{#if is.labels.length}<dt class="text-muted-foreground">Labels</dt>
						<dd>{is.labels.join(', ')}</dd>{/if}
					{#if is.epic}<dt class="text-muted-foreground">Epic</dt>
						<dd class="font-mono">{is.epic}</dd>{/if}
					{#if is.parent}<dt class="text-muted-foreground">Parent</dt>
						<dd class="font-mono">{is.parent}</dd>{/if}
					{#if is.assignee}<dt class="text-muted-foreground">Assignee</dt>
						<dd>{is.assignee}</dd>{/if}
				</dl>
				{#if is.links.length}
					<div class="flex flex-col gap-1.5">
						<h3 class="font-medium">Links</h3>
						<ul class="flex flex-col gap-1">
							{#each is.links as l (l.type + l.key)}
								<li>
									<span class="text-muted-foreground">{l.type}</span>
									<button
										type="button"
										class="font-mono underline"
										onclick={() => (openKey = l.key)}
									>
										{l.key}
									</button>
									{l.summary}
									{#if l.status}<span class="text-muted-foreground">· {l.status}</span>{/if}
								</li>
							{/each}
						</ul>
					</div>
				{/if}
				<div class="flex flex-col gap-1.5">
					<h3 class="font-medium">Description</h3>
					<p class="leading-relaxed whitespace-pre-wrap">
						{is.description || 'No description.'}
					</p>
				</div>
				{#if is.comments.length}
					<div class="flex flex-col gap-3">
						<h3 class="font-medium">Comments</h3>
						{#each is.comments as c, i (i)}
							<div class="flex flex-col gap-1 rounded-md bg-muted/60 px-3 py-2">
								<span class="text-xs text-muted-foreground">{c.author}, {day(c.created)}</span>
								<p class="leading-relaxed whitespace-pre-wrap">{c.body}</p>
							</div>
						{/each}
					</div>
				{/if}
			</div>
		{:else if issue.isError}
			<p class="p-4 text-sm text-destructive">{issue.error.message}</p>
		{:else}
			<p class="p-4 text-sm text-muted-foreground">Loading…</p>
		{/if}
	</Sheet.Content>
</Sheet.Root>

<Dialog.Root bind:open={adding}>
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title>Connect a Jira project</Dialog.Title>
			<Dialog.Description>
				A project on our Jira Data Center, with the service account's personal access token. Zunft
				stores the token encrypted and never shows it again; it only reads.
			</Dialog.Description>
		</Dialog.Header>
		<form class="flex flex-col gap-4" onsubmit={add}>
			<div class="flex flex-col gap-1.5">
				<Label for="jira-url">Server</Label>
				<Input
					id="jira-url"
					bind:value={form.url}
					required
					placeholder="https://jira.example.com"
					class="font-mono"
				/>
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="jira-key">Project key</Label>
				<Input id="jira-key" bind:value={form.key} required placeholder="PAY" class="font-mono" />
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="jira-token">Personal access token</Label>
				<Input
					id="jira-token"
					type="password"
					autocomplete="off"
					bind:value={form.token}
					required
					class="font-mono"
				/>
				<span class="text-xs text-muted-foreground">
					Of the service account, which needs Browse Projects on the project.
				</span>
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="jira-learn">Read issues finished since</Label>
				<Input id="jira-learn" type="date" bind:value={form.learnFrom} class="w-44" />
				<span class="text-xs text-muted-foreground">{learnHelp}</span>
			</div>
			<Dialog.Footer>
				<Button type="button" variant="ghost" onclick={() => (adding = false)}>Cancel</Button>
				<Button type="submit" disabled={busy || !form.key.trim() || !form.token.trim()}>
					{busy ? 'Checking access…' : 'Connect'}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root open={editing !== null} onOpenChange={(open) => !open && (editing = null)}>
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title>{editing?.key}{editing?.name ? ` · ${editing.name}` : ''}</Dialog.Title>
			<Dialog.Description>
				Replace the token, or change which finished issues are read for knowledge.
			</Dialog.Description>
		</Dialog.Header>
		<form class="flex flex-col gap-4" onsubmit={save}>
			<div class="flex flex-col gap-1.5">
				<Label for="jira-new-token">New token</Label>
				<Input
					id="jira-new-token"
					type="password"
					autocomplete="off"
					bind:value={token}
					placeholder="Empty: keep the current one"
					class="font-mono"
				/>
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="jira-edit-learn">Read issues finished since</Label>
				<Input id="jira-edit-learn" type="date" bind:value={learnFrom} class="w-44" />
				<span class="text-xs text-muted-foreground">{learnHelp}</span>
			</div>
			<Dialog.Footer>
				<Button type="button" variant="ghost" onclick={() => (editing = null)}>Cancel</Button>
				<Button type="submit" disabled={busy}>Save</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root open={removing !== null} onOpenChange={(open) => !open && (removing = null)}>
	<Dialog.Content class="sm:max-w-md">
		<Dialog.Header>
			<Dialog.Title>Disconnect {removing?.key}?</Dialog.Title>
			<Dialog.Description>
				Zunft forgets the token and its {removing?.issues ?? 0} issues; agents no longer find them. Memory
				entries learned from them stay. Nothing changes in Jira.
			</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (removing = null)}>Cancel</Button>
			<Button variant="destructive" disabled={busy} onclick={remove}>Disconnect</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
