// A stand-in for @tanstack/svelte-query's createQuery in component tests: the query resolves to
// its query key's value in queryState (set before the component renders), so no network or
// QueryClientProvider is needed and the component sees data on its first render.
export const queryState = {
	sources: [] as unknown[],
	repos: [] as unknown[],
	'github-app': {
		configured: false,
		server: '',
		syncedAt: null as string | null,
		error: '',
		installations: [] as unknown[]
	}
};

export function createQuery(
	builder: () => { queryKey: string[]; queryFn: () => Promise<unknown> }
) {
	const { queryKey } = builder();
	return {
		data: queryState[queryKey[0] as keyof typeof queryState],
		isPending: false,
		error: undefined,
		dataUpdatedAt: 0,
		refetch: () => {}
	};
}

export function resetQueryState() {
	queryState.sources = [];
	queryState.repos = [];
	queryState['github-app'] = {
		configured: false,
		server: '',
		syncedAt: null,
		error: '',
		installations: []
	};
}
