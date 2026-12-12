// Where the page on screen was reached from, within the app: the path of the page before it, or
// null when it was opened from outside (a link someone sent, a bookmark, a reload). The root
// layout keeps it up to date; BackLink reads it. A change of the address within one page (a tab,
// a selection) is not a new page and leaves it alone.
export const cameFrom = $state<{ path: string | null }>({ path: null });
