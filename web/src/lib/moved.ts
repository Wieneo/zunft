// Where the pages of the old layouts moved (December 2026; Home and the Inbox went into Work with D101), so bookmarks and links that agents
// were given keep working. Longest prefixes first.
const moved: [RegExp, string][] = [
	[/^\/$/, '/work'],
	[/^\/approvals(?=\/|$)/, '/work'],
	[/^\/inbox(?=\/|$)/, '/work'],
	[/^\/work-items\/tickets(?=\/|$)/, '/work/tasks'],
	[/^\/work-items(?=\/[^/]+$)/, '/work/reviews'],
	[/^\/work-items(?=\/|$)/, '/work'],
	[/^\/runs(?=\/|$)/, '/guild/runs'],
	[/^\/capacity(?=\/|$)/, '/guild/capacity'],
	[/^\/findings(?=\/|$)/, '/knowledge/findings'],
	[/^\/memory(?=\/|$)/, '/knowledge/memory'],
	[/^\/consults(?=\/|$)/, '/knowledge/consults'],
	[/^\/catalog\/sources(?=\/|$)/, '/settings/sources'],
	[/^\/catalog\/names(?=\/|$)/, '/settings/names'],
	[/^\/catalog$/, '/knowledge/repos'],
	[/^\/catalog(?=\/|$)/, '/knowledge'],
	[/^\/settings\/tokens(?=\/|$)/, '/tokens'],
	[/^\/audit(?=\/|$)/, '/settings/audit'],
	// What waits for a person is in Work (D106).
	[/^\/knowledge\/review(?=\/|$)/, '/work?tab=confirm'],
	// Services are a view of the repositories (D106).
	[/^\/knowledge\/services(?=\/|$)/, '/knowledge/repos?view=services']
];

/** The new path for a page of the old layout, or null. */
export function movedTo(pathname: string): string | null {
	for (const [from, to] of moved) {
		if (from.test(pathname)) return pathname.replace(from, to);
	}
	return null;
}
