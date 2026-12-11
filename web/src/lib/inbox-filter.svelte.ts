// Which repositories the Inbox shows: all but some (`except`), or only some (`only`). The empty
// name stands for items that aren't about one repository, such as consults. Kept in this
// browser, so the choice stays across visits.
export type RepoFilter = { mode: 'except' | 'only'; repos: string[] };

const key = 'zunft.inbox.repos';

function load(): RepoFilter {
	try {
		const v = JSON.parse(localStorage.getItem(key) ?? '') as RepoFilter;
		if ((v.mode === 'except' || v.mode === 'only') && Array.isArray(v.repos)) return v;
	} catch {
		// nothing saved, or unreadable: show everything
	}
	return { mode: 'except', repos: [] };
}

export const repoFilter = $state<RepoFilter>(load());

function save() {
	try {
		localStorage.setItem(key, JSON.stringify(repoFilter));
	} catch {
		// private mode: the filter lasts for this page only
	}
}

export function shows(repo: string): boolean {
	return repoFilter.mode === 'only'
		? repoFilter.repos.includes(repo)
		: !repoFilter.repos.includes(repo);
}

/** Shows or hides one repository. Unchecking the last one of `only` shows everything again. */
export function toggle(repo: string) {
	const has = repoFilter.repos.includes(repo);
	repoFilter.repos = has ? repoFilter.repos.filter((r) => r !== repo) : [...repoFilter.repos, repo];
	if (repoFilter.mode === 'only' && repoFilter.repos.length === 0) repoFilter.mode = 'except';
	save();
}

export function only(repo: string) {
	repoFilter.mode = 'only';
	repoFilter.repos = [repo];
	save();
}

export function showAll() {
	repoFilter.mode = 'except';
	repoFilter.repos = [];
	save();
}

export function filtering(): boolean {
	return repoFilter.mode === 'only' || repoFilter.repos.length > 0;
}
