import { redirect } from '@sveltejs/kit';
import { movedTo } from '#lib/moved.js';
import type { LayoutLoad } from './$types';

// Zunft's UI is a client-side app served by the Go backend.
export const ssr = false;
export const prerender = false;

export const load: LayoutLoad = ({ url }) => {
	const to = movedTo(url.pathname);
	if (to) redirect(308, to + url.search);
};
