<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import SourcesCard from '#lib/components/catalog/SourcesCard.svelte';
	import GitHubAppCard from '#lib/components/catalog/GitHubAppCard.svelte';
	import { api, unwrap, type Repo } from '#lib/api/client.js';
	import { reposQuery, sourcesQuery } from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';

	const qc = useQueryClient();
	const repos = createQuery(() => reposQuery());
	const sources = createQuery(() => sourcesQuery());
	// Archived repositories (archived on their server, gone, filtered out) wait behind a toggle.
	let showArchived = $state(false);
	const active = $derived((repos.data ?? []).filter((r) => !r.archivedAt));
	const archived = $derived((repos.data ?? []).filter((r) => r.archivedAt));
	const shown = $derived(showArchived ? [...active, ...archived] : active);
	const sourceOf = (r: Repo) => {
		const s = sources.data?.find((x) => x.id === r.sourceId);
		if (!s) return 'added by hand';
		const kind = s.app ? 'GitHub App' : s.kind === 'github' ? 'GitHub' : 'GitLab';
		return `${kind} · ${s.scope}`;
	};

	const empty = { name: '', remote: '', defaultBranch: 'main', token: '' };
	let form = $state({ ...empty });
	let busy = $state(false);

	// Editing a repository's default branch.
	let editing = $state<Repo | null>(null);
	let edit = $state({ defaultBranch: '', token: '' });

	function startEdit(r: Repo) {
		editing = r;
		edit = { defaultBranch: r.defaultBranch, token: '' };
	}

	async function sync(r: Repo) {
		try {
			await unwrap(api.POST('/api/repos/{id}/sync', { params: { path: { id: r.id } } }));
			toast.success(`Fetching ${r.name}.`);
			setTimeout(() => void qc.invalidateQueries({ queryKey: ['repos'] }), 3000);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!editing) return;
		busy = true;
		try {
			await unwrap(
				api.PATCH('/api/repos/{id}', {
					params: { path: { id: editing.id } },
					body: { ...edit, token: edit.token.trim() ? edit.token : undefined }
				})
			);
			void qc.invalidateQueries({ queryKey: ['repos'] });
			editing = null;
			toast.success('Repository saved.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	async function add(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			await unwrap(api.POST('/api/repos', { body: form }));
			form = { ...empty };
			void qc.invalidateQueries({ queryKey: ['repos'] });
			void qc.invalidateQueries({ queryKey: ['internal-names'] });
			toast.success('Repository added.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	async function remove(id: string) {
		try {
			await unwrap(api.DELETE('/api/repos/{id}', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['repos'] });
			toast.success('Repository removed.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}
</script>

<PageHeader
	title="Git servers and repositories"
	description="Where the guild's repositories come from: the git servers Zunft lists, and repositories added by hand."
/>
<div class="mb-5"><GitHubAppCard /></div>
<div class="mb-5"><SourcesCard /></div>
<div class="flex flex-col gap-5">
	<div class="min-w-0 overflow-x-auto rounded-xl border">
		<Table.Root>
			<Table.Header>
				<Table.Row>
					<Table.Head>Repository</Table.Head>
					<Table.Head>Remote</Table.Head>
					<Table.Head>Default branch</Table.Head>
					<Table.Head>Synced</Table.Head>
					<Table.Head><span class="sr-only">Actions</span></Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each shown as r (r.id)}
					<Table.Row class={r.archivedAt ? 'opacity-60' : ''}>
						<Table.Cell>
							<a
								href={resolve('/(app)/knowledge/repos/[id]', { id: r.id })}
								class="font-mono font-medium hover:underline"
							>
								{r.name}
							</a>
							<span class="block text-xs text-muted-foreground">
								{r.archivedAt
									? `Archived: ${r.archivedReason}`
									: sourceOf(r) + (r.hasToken ? ` · token ${r.tokenHint || 'set'}` : '')}
							</span>
						</Table.Cell>
						<Table.Cell
							class="max-w-48 truncate font-mono text-xs text-muted-foreground"
							title={r.remote}
						>
							{r.remote}
						</Table.Cell>
						<Table.Cell class="font-mono text-sm">{r.defaultBranch}</Table.Cell>
						<Table.Cell class="text-sm whitespace-nowrap">
							{#if r.syncError}
								<span class="text-destructive" title={r.syncError}>Fetch failed</span>
							{:else if r.syncedAt}
								<span class="text-muted-foreground" title="The worker's clone, at {r.headSha}">
									{timeAgo(r.syncedAt)} ·
									<span class="font-mono text-xs">{r.headSha.slice(0, 8)}</span>
								</span>
							{:else}
								<span class="text-muted-foreground">not yet</span>
							{/if}
						</Table.Cell>
						<Table.Cell class="text-right whitespace-nowrap">
							{#if !r.archivedAt}
								<Button size="sm" variant="ghost" onclick={() => sync(r)}>Sync</Button>
								<Button size="sm" variant="ghost" onclick={() => startEdit(r)}>Edit</Button>
							{/if}
							{#if !r.sourceId}
								<Button
									size="sm"
									variant="ghost"
									class="text-destructive"
									onclick={() => remove(r.id)}
								>
									Remove
								</Button>
							{/if}
						</Table.Cell>
					</Table.Row>
				{:else}
					<Table.Row>
						<Table.Cell colspan={5} class="py-10 text-center text-muted-foreground">
							{repos.isPending ? 'Loading…' : 'No repositories yet.'}
						</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
		{#if archived.length}
			<button
				type="button"
				class="w-full border-t px-4 py-2 text-left text-sm text-muted-foreground hover:text-foreground"
				onclick={() => (showArchived = !showArchived)}
			>
				{showArchived ? 'Hide' : 'Show'}
				{archived.length} archived {archived.length === 1 ? 'repository' : 'repositories'}
			</button>
		{/if}
	</div>

	<Card.Root id="add-repo" class="max-w-xl scroll-mt-24">
		<Card.Header>
			<Card.Title>Add a repository by hand</Card.Title>
			<Card.Description>
				For one that isn't on a git server above. Agents clone it through Zunft's read-only git
				proxy and never see its credentials.
			</Card.Description>
		</Card.Header>
		<Card.Content>
			<form class="flex flex-col gap-4" onsubmit={add}>
				<div class="flex flex-col gap-2">
					<Label for="repo-name">Name</Label>
					<Input
						id="repo-name"
						bind:value={form.name}
						required
						placeholder="billing-api"
						class="font-mono"
					/>
				</div>
				<div class="flex flex-col gap-2">
					<Label for="repo-remote">Remote</Label>
					<Input
						id="repo-remote"
						bind:value={form.remote}
						required
						placeholder="https://github.com/example-org/billing-api"
						class="font-mono"
					/>
					<span class="text-xs text-muted-foreground">
						An https URL. In development also an absolute path to a local repository.
					</span>
				</div>
				<div class="flex flex-col gap-2">
					<Label for="repo-branch">Default branch</Label>
					<Input id="repo-branch" bind:value={form.defaultBranch} class="font-mono" />
				</div>
				<div class="flex flex-col gap-2">
					<Label for="repo-token">Token</Label>
					<Input
						id="repo-token"
						type="password"
						autocomplete="off"
						bind:value={form.token}
						class="font-mono"
					/>
					<span class="text-xs text-muted-foreground">
						For a private repository: an https token with read access, and write too if Zunft pushes
						into it. Empty: a public repository. Stored encrypted.
					</span>
				</div>
				<Button type="submit" class="self-start" disabled={busy}>Add repository</Button>
			</form>
		</Card.Content>
	</Card.Root>
</div>

<Dialog.Root
	open={editing !== null}
	onOpenChange={(o) => {
		if (!o) editing = null;
	}}
>
	<Dialog.Content class="sm:max-w-md">
		<form class="flex flex-col gap-4" onsubmit={save}>
			<Dialog.Header>
				<Dialog.Title>Edit {editing?.name}</Dialog.Title>
				<Dialog.Description>Name and remote stay as they are.</Dialog.Description>
			</Dialog.Header>
			<div class="flex flex-col gap-2">
				<Label for="edit-branch">Default branch</Label>
				<Input id="edit-branch" bind:value={edit.defaultBranch} required class="font-mono" />
			</div>
			{#if editing && !editing.sourceId}
				<div class="flex flex-col gap-2">
					<Label for="edit-token">Token</Label>
					<Input
						id="edit-token"
						type="password"
						autocomplete="off"
						bind:value={edit.token}
						placeholder={editing.hasToken
							? editing.tokenHint || 'Empty: keep the current one'
							: 'Empty: public'}
						class="font-mono"
					/>
				</div>
			{/if}
			<Dialog.Footer>
				<Button type="button" variant="outline" onclick={() => (editing = null)}>Cancel</Button>
				<Button type="submit" disabled={busy}>Save</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
