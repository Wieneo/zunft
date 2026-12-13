import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vitest/config';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';

export default defineConfig({
	plugins: [
		tailwindcss(),
		sveltekit({
			compilerOptions: {
				// Force runes mode for the project, except for libraries. Can be removed in svelte 6.
				runes: ({ filename }) =>
					filename.split(/[/\\]/).includes('node_modules') ? undefined : true
			},
			// Single-page app: the Go server serves index.html for unknown paths.
			adapter: adapter({ fallback: 'index.html' })
		})
	],
	test: {
		environment: 'node',
		include: ['src/**/*.test.ts']
	},
	server: {
		port: 5175,
		strictPort: true,
		proxy: {
			'/api': 'http://localhost:8070',
			'/auth': 'http://localhost:8070',
			// The MCP server and the model endpoint, so the addresses the UI shows (this origin +
			// /mcp, + /v1) work in dev too.
			'/mcp': 'http://localhost:8070',
			'/v1': 'http://localhost:8070'
		}
	}
});
