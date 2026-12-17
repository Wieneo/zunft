<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { api, unwrap, type Source } from '#lib/api/client.js';
	import { githubAppQuery, sourcesQuery } from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Git servers Zunft reads repositories from (D77): a GitHub organisation or a GitLab group,
	// with a read-only token, or — where the GitHub App covers it — no token at all (D128). The
	// worker lists them and keeps the repositories in step.
	const qc = useQueryClient();
	const sources = createQuery(() => sourcesQuery());
	const app = createQuery(() => githubAppQuery());

	// The first-run dialog's "Add a git server" opens this dialog through `?add=1`: it opens at
	// once, and the ask leaves the address, so it doesn't open again when the page re-renders.
	$effect(() => {
		if (page.url.searchParams.get('add') !== '1' || adding) return;
		adding = true;
		const q = new URLSearchParams(page.url.search);
		q.delete('add');
		const qs = q.toString();
		void goto(`${page.url.pathname}${qs ? `?${qs}` : ''}` as ResolvedPathname, {
			replace: true,
			reset: false
		});
	});

	const kinds = { github: 'GitHub', gitlab: 'GitLab' } as const;
	const host = (u: string) => {
		try {
			return new URL(u).host;
		} catch {
			return u;
		}
	};
	const lines = (s: string) =>
		s
			.split('\n')
			.map((l) => l.trim())
			.filter(Boolean);

	// Adding a source.
	let adding = $state(false);
	let busy = $state(false);
	const empty = {
		kind: 'github' as Source['kind'],
		url: '',
		scope: '',
		token: '',
		includes: '',
		excludes: ''
	};
	let form = $state({ ...empty });

	async function add(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			await unwrap(
				api.POST('/api/sources', {
					body: {
						kind: form.kind,
						url: form.url,
						scope: form.scope,
						token: form.token,
						includes: lines(form.includes),
						excludes: lines(form.excludes)
					}
				})
			);
			adding = false;
			form = { ...empty };
			refresh();
			toast.success('Source added. The worker lists its repositories now.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	// Editing a source's token and filters.
	let editing = $state<Source | null>(null);
	let edit = $state({ token: '', includes: '', excludes: '' });

	function startEdit(s: Source) {
		editing = s;
		edit = { token: '', includes: s.includes.join('\n'), excludes: s.excludes.join('\n') };
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!editing) return;
		busy = true;
		try {
			await unwrap(
				api.PATCH('/api/sources/{id}', {
					params: { path: { id: editing.id } },
					body: {
						token: edit.token.trim() ? edit.token : undefined,
						includes: lines(edit.includes),
						excludes: lines(edit.excludes)
					}
				})
			);
			editing = null;
			refresh();
			toast.success('Source saved. The worker lists its repositories again.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	let removing = $state<Source | null>(null);

	async function remove() {
		if (!removing) return;
		busy = true;
		try {
			await unwrap(api.DELETE('/api/sources/{id}', { params: { path: { id: removing.id } } }));
			removing = null;
			refresh();
			toast.success('Source removed; its repositories stay, archived.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	async function syncNow(s: Source) {
		try {
			await unwrap(api.POST('/api/sources/{id}/sync', { params: { path: { id: s.id } } }));
			toast.success(`Listing ${s.scope}.`);
			setTimeout(refresh, 3000);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	function refresh() {
		void qc.invalidateQueries({ queryKey: ['sources'] });
		void qc.invalidateQueries({ queryKey: ['repos'] });
	}

	const patternHelp =
		'One pattern per line, matched against the path: * and ? within a segment, e.g. payments/* or */legacy-*.';
</script>

<Card.Root>
	<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-3">
		<div class="flex min-w-0 flex-col gap-1.5">
			<Card.Title>Git servers</Card.Title>
			<Card.Description>
				Zunft lists the repositories of these organisations and groups and keeps them in step: new
				ones are added, renamed ones followed, archived and deleted ones archived here too.
			</Card.Description>
		</div>
		<Button onclick={() => (adding = true)}>Add a git server</Button>
	</Card.Header>
	{#if (sources.data ?? []).length}
		<Card.Content>
			<ul class="flex flex-col divide-y rounded-lg border">
				{#each sources.data ?? [] as s (s.id)}
					<li class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-3">
						<div class="flex min-w-0 flex-col gap-0.5">
							<span class="font-medium">
								{kinds[s.kind]} · <span class="font-mono">{host(s.url)}/{s.scope}</span>
							</span>
							<span class="text-xs text-muted-foreground">
								{s.repos}
								{s.repos === 1 ? 'repository' : 'repositories'}{s.archived
									? `, ${s.archived} archived`
									: ''} ·
								{s.app
									? 'listed by the GitHub App'
									: s.hasToken
										? `token ${s.tokenHint || 'set'}`
										: 'no token: public repositories only'}
								{#if s.includes.length}· only {s.includes.join(', ')}{/if}
								{#if s.excludes.length}· not {s.excludes.join(', ')}{/if}
							</span>
							<span
								class={cn('text-xs', s.syncError ? 'text-destructive' : 'text-muted-foreground')}
							>
								{#if s.syncError}
									Listing failed: {s.syncError}
								{:else if s.syncedAt}
									Listed {timeAgo(s.syncedAt)}
								{:else}
									Listing…
								{/if}
							</span>
						</div>
						<div class="flex shrink-0 gap-1">
							<Button size="sm" variant="ghost" onclick={() => syncNow(s)}>List now</Button>
							<Button size="sm" variant="ghost" onclick={() => startEdit(s)}>Edit</Button>
							<Button
								size="sm"
								variant="ghost"
								class="text-destructive"
								onclick={() => (removing = s)}
							>
								Remove
							</Button>
						</div>
					</li>
				{/each}
			</ul>
		</Card.Content>
	{/if}
</Card.Root>

<Dialog.Root bind:open={adding}>
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title>Add a git server</Dialog.Title>
			<Dialog.Description>
				A GitHub organisation or a GitLab group, with a read-only token. Zunft stores the token
				encrypted and never shows it again; only the worker uses it.
			</Dialog.Description>
		</Dialog.Header>
		<form class="flex flex-col gap-4" onsubmit={add}>
			<div class="flex gap-2" role="radiogroup" aria-label="Server">
				{#each Object.entries(kinds) as [k, label] (k)}
					<Button
						type="button"
						variant={form.kind === k ? 'default' : 'outline'}
						role="radio"
						aria-checked={form.kind === k}
						onclick={() => (form.kind = k as Source['kind'])}
					>
						{label}
					</Button>
				{/each}
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="source-url">Server</Label>
				<Input
					id="source-url"
					bind:value={form.url}
					required={form.kind === 'gitlab'}
					placeholder={form.kind === 'github' ? 'https://github.com' : 'https://gitlab.example.com'}
					class="font-mono"
				/>
				{#if form.kind === 'github'}
					<span class="text-xs text-muted-foreground">
						Empty for github.com; the address of a GitHub Enterprise server otherwise.
					</span>
				{/if}
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="source-scope">{form.kind === 'github' ? 'Organisation' : 'Group'}</Label>
				<Input
					id="source-scope"
					bind:value={form.scope}
					required
					placeholder={form.kind === 'github' ? 'example-org' : 'platform/payments'}
					class="font-mono"
				/>
				{#if form.kind === 'gitlab'}
					<span class="text-xs text-muted-foreground">
						The group's path; its subgroups are included.
					</span>
				{/if}
			</div>
			<div class="flex flex-col gap-1.5">
				<Label for="source-token">Token</Label>
				<Input
					id="source-token"
					type="password"
					autocomplete="off"
					bind:value={form.token}
					class="font-mono"
				/>
				<span class="text-xs text-muted-foreground">
					{form.kind === 'github' && app.data?.configured
						? "Leave it empty and the GitHub App lists this organisation; a read-only token is only needed where the App isn't installed."
						: form.kind === 'github'
							? 'A fine-grained token with read access to Contents and Metadata of the organisation’s repositories. Empty: public repositories only.'
							: 'A group access token with the read_api and read_repository scopes.'}
				</span>
			</div>
			<div class="grid gap-4 sm:grid-cols-2">
				<div class="flex flex-col gap-1.5">
					<Label for="source-includes">Only (optional)</Label>
					<Textarea id="source-includes" bind:value={form.includes} rows={3} class="font-mono" />
				</div>
				<div class="flex flex-col gap-1.5">
					<Label for="source-excludes">Not (optional)</Label>
					<Textarea id="source-excludes" bind:value={form.excludes} rows={3} class="font-mono" />
				</div>
				<span class="text-xs text-muted-foreground sm:col-span-2">{patternHelp}</span>
			</div>
			<Dialog.Footer>
				<Button type="button" variant="ghost" onclick={() => (adding = false)}>Cancel</Button>
				<Button type="submit" disabled={busy || !form.scope.trim()}>
					{busy ? 'Checking access…' : 'Add'}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root open={editing !== null} onOpenChange={(open) => !open && (editing = null)}>
	<Dialog.Content class="sm:max-w-lg">
		<Dialog.Header>
			<Dialog.Title>{editing ? `${kinds[editing.kind]} · ${editing.scope}` : ''}</Dialog.Title>
			<Dialog.Description>
				Replace the token, or change which repositories Zunft takes.
			</Dialog.Description>
		</Dialog.Header>
		<form class="flex flex-col gap-4" onsubmit={save}>
			<div class="flex flex-col gap-1.5">
				<Label for="source-new-token">New token</Label>
				<Input
					id="source-new-token"
					type="password"
					autocomplete="off"
					bind:value={edit.token}
					placeholder="Empty: keep the current one"
					class="font-mono"
				/>
			</div>
			<div class="grid gap-4 sm:grid-cols-2">
				<div class="flex flex-col gap-1.5">
					<Label for="source-edit-includes">Only</Label>
					<Textarea
						id="source-edit-includes"
						bind:value={edit.includes}
						rows={3}
						class="font-mono"
					/>
				</div>
				<div class="flex flex-col gap-1.5">
					<Label for="source-edit-excludes">Not</Label>
					<Textarea
						id="source-edit-excludes"
						bind:value={edit.excludes}
						rows={3}
						class="font-mono"
					/>
				</div>
				<span class="text-xs text-muted-foreground sm:col-span-2">{patternHelp}</span>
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
			<Dialog.Title>Remove {removing?.scope}?</Dialog.Title>
			<Dialog.Description>
				Zunft stops listing it and forgets its token. Its {removing?.repos ?? 0} repositories stay, archived,
				with their reviews, tasks and runs; they're no longer fetched.
			</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (removing = null)}>Cancel</Button>
			<Button variant="destructive" disabled={busy} onclick={remove}>Remove</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
