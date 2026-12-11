<script lang="ts">
	import { parsePatch } from 'diff';

	// A unified diff, file by file, with old and new line numbers. Parsed by jsdiff; every
	// line is rendered as text.
	let { diff }: { diff: string } = $props();

	type Row = {
		kind: 'ctx' | 'add' | 'del' | 'hunk' | 'note';
		text: string;
		old?: number;
		new?: number;
	};

	const files = $derived.by(() => {
		let patches: ReturnType<typeof parsePatch>;
		try {
			patches = parsePatch(diff);
		} catch {
			return [];
		}
		return patches.map((p) => {
			const strip = (n?: string) => (n ?? '').replace(/^[ab]\//, '');
			const oldName = strip(p.oldFileName);
			const newName = strip(p.newFileName);
			const name = newName === '/dev/null' ? oldName : newName;
			const rows: Row[] = [];
			let added = 0;
			let deleted = 0;
			for (const h of p.hunks) {
				rows.push({
					kind: 'hunk',
					text: `@@ -${h.oldStart},${h.oldLines} +${h.newStart},${h.newLines} @@`
				});
				let o = h.oldStart;
				let n = h.newStart;
				for (const line of h.lines) {
					const text = line.slice(1);
					if (line.startsWith('+')) {
						rows.push({ kind: 'add', text, new: n++ });
						added++;
					} else if (line.startsWith('-')) {
						rows.push({ kind: 'del', text, old: o++ });
						deleted++;
					} else if (line.startsWith('\\')) {
						rows.push({ kind: 'note', text: line });
					} else {
						rows.push({ kind: 'ctx', text, old: o++, new: n++ });
					}
				}
			}
			const state =
				oldName === '/dev/null' ? 'added' : newName === '/dev/null' ? 'deleted' : 'changed';
			return { name, state, rows, added, deleted, binary: p.hunks.length === 0 };
		});
	});

	const rowClass: Record<Row['kind'], string> = {
		ctx: '',
		add: 'bg-emerald-500/10',
		del: 'bg-red-500/10',
		hunk: 'bg-muted text-muted-foreground',
		note: 'text-muted-foreground'
	};
	const sign: Record<Row['kind'], string> = { ctx: ' ', add: '+', del: '−', hunk: '', note: '' };
</script>

<div class="flex flex-col gap-3">
	{#each files as f (f.name)}
		<details open={f.rows.length < 400} class="overflow-hidden rounded-lg border">
			<summary
				class="flex cursor-pointer items-center justify-between gap-3 bg-muted/50 px-3 py-2 font-mono text-xs"
			>
				<span class="min-w-0 truncate" title={f.name}>
					{f.name}
					{#if f.state !== 'changed'}<span class="text-muted-foreground"> · {f.state}</span>{/if}
				</span>
				<span class="shrink-0 tabular-nums">
					<span class="text-emerald-700 dark:text-emerald-400">+{f.added}</span>
					<span class="text-red-700 dark:text-red-400">−{f.deleted}</span>
				</span>
			</summary>
			{#if f.binary}
				<p class="px-3 py-2 text-xs text-muted-foreground">Binary file, or only renamed.</p>
			{:else}
				<div class="overflow-x-auto">
					<table class="w-full border-collapse font-mono text-xs leading-5">
						<tbody>
							{#each f.rows as r, i (i)}
								<tr class={rowClass[r.kind]}>
									{#if r.kind === 'hunk' || r.kind === 'note'}
										<td colspan="4" class="px-3 py-0.5 whitespace-pre">{r.text}</td>
									{:else}
										<td class="w-10 pr-2 text-right text-muted-foreground select-none">
											{r.old ?? ''}
										</td>
										<td class="w-10 pr-2 text-right text-muted-foreground select-none">
											{r.new ?? ''}
										</td>
										<td class="w-4 text-muted-foreground select-none">{sign[r.kind]}</td>
										<td class="pr-3 whitespace-pre">{r.text}</td>
									{/if}
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		</details>
	{:else}
		<p class="text-sm text-muted-foreground">No diff.</p>
	{/each}
</div>
