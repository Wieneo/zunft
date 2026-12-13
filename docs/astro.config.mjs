// @ts-check
import { defineConfig } from 'astro/config';
import { unified } from '@astrojs/markdown-remark';
import starlight from '@astrojs/starlight';
import mermaid from 'astro-mermaid';
import starlightLinksValidator from 'starlight-links-validator';
import starlightLlmsTxt from 'starlight-llms-txt';
import { repoLinks } from './src/plugins/repo-links.mjs';
import { decisionLinks } from './src/plugins/decision-links.mjs';

const base = '/zunft';

export default defineConfig({
	site: 'https://zunft-org.github.io',
	base,
	trailingSlash: 'always',
	markdown: {
		processor: unified({ remarkPlugins: [repoLinks({ base }), decisionLinks({ base })] }),
	},
	vite: { server: { fs: { allow: ['..'] } } },
	integrations: [
		// Diagrams sit on a light panel in both site themes, in the app's colours.
		mermaid({
			theme: 'base',
			autoTheme: false,
			mermaidConfig: {
				fontFamily: "'Inter Variable', system-ui, sans-serif",
				flowchart: { curve: 'basis', padding: 14, nodeSpacing: 36, rankSpacing: 44, wrappingWidth: 300 },
				themeVariables: {
					fontFamily: "'Inter Variable', system-ui, sans-serif",
					fontSize: '15px',
					primaryColor: '#efedff',
					primaryTextColor: '#16133a',
					primaryBorderColor: '#4f3df5',
					secondaryColor: '#ffffff',
					tertiaryColor: '#f6f5fd',
					lineColor: '#8e8aab',
					textColor: '#16133a',
					clusterBkg: '#ffffff',
					clusterBorder: '#d9d5ec',
					edgeLabelBackground: '#fbfaff',
				},
			},
		}),
		starlight({
			title: 'Zunft',
			description:
				'A self-hosted AI hub for engineering teams: agents that review, index, audit and code on a model you run yourself, with a human ack before anything is written.',
			logo: { light: './src/assets/logo.svg', dark: './src/assets/logo-inverse.svg' },
			favicon: '/favicon.svg',
			social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/zunft-org/zunft' }],
			editLink: { baseUrl: 'https://github.com/zunft-org/zunft/edit/main/docs/' },
			lastUpdated: true,
			customCss: ['./src/styles/theme.css'],
			plugins: [
				starlightLinksValidator({ errorOnLocalLinks: false, exclude: [`${base}/project/decisions/#d*`] }),
				starlightLlmsTxt({
					projectName: 'Zunft',
					description:
						'Zunft is a self-hosted AI hub for engineering teams. Agents (QA, Engineer, Architect, Indexer, Auditor, Compactor) run in sandboxes without internet on a model the team runs itself; nothing is written to GitHub or Jira without an engineer’s ack, and nothing internal leaves the organisation.',
					customSets: [
						{ label: 'Getting started', paths: ['start/**', 'guides/**'] },
						{ label: 'How Zunft works', paths: ['concepts/**'] },
					],
				}),
			],
			sidebar: [
				{
					label: 'Start here',
					items: [
						{ label: 'What is Zunft?', slug: 'start/introduction' },
						{ label: 'Quickstart', slug: 'start/quickstart' },
						{ label: 'A 30-minute tour', slug: 'start/tour' },
					],
				},
				{
					label: 'Guides',
					items: [
						{ label: 'Connect your laptop', slug: 'guides/laptop' },
						{ label: 'Choose a model', slug: 'guides/model' },
						{ label: 'Connect repositories and Jira', slug: 'guides/sources' },
						{ label: 'Deploy to Kubernetes', slug: 'guides/deploy' },
						{ label: 'Agent runs in Kubernetes', slug: 'guides/runs-in-kubernetes' },
						{ label: 'Before you go live', slug: 'guides/go-live' },
						{ label: 'Develop Zunft', slug: 'guides/development' },
					],
				},
				{
					label: 'Concepts',
					items: [
						{ label: 'Cases and Work', slug: 'concepts/cases-and-work' },
						{ label: 'The chat', slug: 'concepts/chat' },
						{ label: 'The agents', slug: 'concepts/agents' },
						{ label: 'Agent runs', slug: 'concepts/runs' },
						{ label: 'What Zunft knows', slug: 'concepts/knowledge' },
						{ label: 'Memory', slug: 'concepts/memory' },
						{ label: 'Model capacity', slug: 'concepts/model-proxy' },
						{ label: 'Large reviews', slug: 'concepts/large-reviews' },
						{ label: 'What may leave', slug: 'concepts/egress' },
						{ label: 'Security', slug: 'concepts/security' },
					],
				},
				{
					label: 'Reference',
					items: [
						{ label: 'Configuration', slug: 'reference/configuration' },
						{ label: 'Tools', slug: 'reference/mcp-tools' },
						{ label: 'Glossary', slug: 'reference/glossary' },
					],
				},
				{
					label: 'Project',
					items: [
						{ label: 'Architecture', slug: 'project/architecture' },
						{ label: 'Tech stack and look', slug: 'project/tech-stack' },
						{ label: 'The full design', slug: 'project/design' },
						{ label: 'Egress review', slug: 'project/egress-review' },
						{ label: 'Decisions', slug: 'project/decisions' },
						{
							label: 'Roadmap',
							link: 'https://github.com/zunft-org/zunft/blob/main/ROADMAP.md',
							attrs: { target: '_blank' },
						},
					],
				},
			],
		}),
	],
});
