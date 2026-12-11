import type { CatalogRepo, LinkEvidence, RepoLink } from '#lib/api/client.js';

// How repositories hang together (D87): the three kinds of link, their colours and words.
export type LinkKind = RepoLink['kind'];

export const linkKinds: { kind: LinkKind; label: string; color: string; text: string }[] = [
	{ kind: 'calls', label: 'Calls', color: '#4f3df5', text: 'text-[#4f3df5]' },
	{ kind: 'library', label: 'Libraries', color: '#b45309', text: 'text-[#9a4508]' },
	{ kind: 'deploys', label: 'Deploys', color: '#0e7490', text: 'text-[#0e7490]' }
];

export const kindColor = (k: LinkKind) => linkKinds.find((x) => x.kind === k)?.color ?? '#6e6b8c';

/** What a link says, read from one end: "calls", "is called by", … */
export function verb(kind: LinkKind, outgoing: boolean): string {
	switch (kind) {
		case 'calls':
			return outgoing ? 'calls' : 'is called by';
		case 'library':
			return outgoing ? 'uses the library' : 'is used as a library by';
		case 'deploys':
			return outgoing ? 'deploys' : 'is deployed by';
	}
}

/** A repository's own name, without its group: billing-api of payments/billing-api. */
export const shortName = (name: string) => name.slice(name.lastIndexOf('/') + 1);

/**
 * The group a repository is shown in: its git server (GitHub or GitLab, with the organisation or
 * group it reads) and the path above the repository, e.g. "GitLab · platform/payments". Added by
 * hand: its path only.
 */
export function groupOf(r: Pick<CatalogRepo, 'name' | 'source'>): string {
	const server = r.source ? r.source.split(' · ')[0] : 'Added by hand';
	const i = r.name.lastIndexOf('/');
	const path = i > 0 ? r.name.slice(0, i) : '';
	return path ? `${server} · ${path}` : server;
}

const origins: Record<string, string> = {
	agent: 'the Indexer',
	rule: 'a rule',
	guess: 'a guess',
	human: 'an engineer'
};

/** One line on how a link was found: what, by whom, where and at which commit. */
export function how(e: LinkEvidence): string {
	let t = e.note.replace(/[.\s]+$/, '');
	if (e.origin !== 'human') t += `, by ${origins[e.origin]}`;
	if (e.repo) t += `, in ${shortName(e.repo)}`;
	if (e.commit) t += ` at ${e.commit.slice(0, 8)}`;
	return t;
}

/** A line as Zunft read it, split around the part the Indexer quoted (D93), to mark it. */
export function marked(text: string, quote = ''): [string, string, string] {
	const q = quote.trim().replace(/^["'`]+|["'`]+$/g, '');
	const i = q ? text.toLowerCase().indexOf(q.toLowerCase()) : -1;
	if (i < 0) return [text, '', ''];
	return [text.slice(0, i), text.slice(i, i + q.length), text.slice(i + q.length)];
}
