import BookOpen from '@lucide/svelte/icons/book-open';
import ScanSearch from '@lucide/svelte/icons/scan-search';
import Wrench from '@lucide/svelte/icons/wrench';
import CheckCheck from '@lucide/svelte/icons/check-check';
import Shrink from '@lucide/svelte/icons/shrink';
import DraftingCompass from '@lucide/svelte/icons/drafting-compass';

// The guild's agents as the UI shows them: each has a colour and an icon, so a run, a proposal or
// a finding shows at a glance who made it. Roles are the runs' `role` values (docs/src/content/docs/concepts/agents.md).
export type Role = 'indexer' | 'auditor' | 'compactor' | 'architect' | 'engineer' | 'qa';

export type Agent = {
	role: Role;
	name: string;
	icon: typeof Wrench;
	/** Background class for the agent's badge. */
	bg: string;
	/** Text class in the agent's colour. */
	text: string;
	does: string;
	starts: string;
};

export const agents: Agent[] = [
	{
		role: 'indexer',
		name: 'Indexer',
		icon: BookOpen,
		bg: 'bg-agent-indexer',
		text: 'text-agent-indexer',
		does: 'Reads repositories and writes their summaries, finds the services in them, and learns facts from finished Jira issues.',
		starts: 'when a repository changes, and for each finished Jira issue'
	},
	{
		role: 'auditor',
		name: 'Auditor',
		icon: ScanSearch,
		bg: 'bg-agent-auditor',
		text: 'text-agent-auditor',
		does: 'Looks for risks in a repository and reports only what it can show in a file; Zunft checks each finding.',
		starts: 'on its schedule, or when someone asks'
	},
	{
		role: 'compactor',
		name: 'Compactor',
		icon: Shrink,
		bg: 'bg-agent-compactor',
		text: 'text-agent-compactor',
		does: 'Checks open findings against the repositories related to theirs, and proposes to dismiss what one of them handles; a person decides.',
		starts: 'when a related repository changes, or when someone asks'
	},
	{
		role: 'architect',
		name: 'Architect',
		icon: DraftingCompass,
		bg: 'bg-agent-architect',
		text: 'text-agent-architect',
		does: 'Plans every change before it is built: which repositories it touches, one task for each, and the code the plan rests on. A plan whose quotes Zunft finds starts at once; another waits for a person.',
		starts: 'with every case that changes something'
	},
	{
		role: 'engineer',
		name: 'Engineer',
		icon: Wrench,
		bg: 'bg-agent-engineer',
		text: 'text-agent-engineer',
		does: 'Builds one task of a plan: changes the code of one repository in a sandbox and runs the tests. Nothing is pushed before a person acks it.',
		starts: "on each task of the Architect's plan"
	},
	{
		role: 'qa',
		name: 'QA',
		icon: CheckCheck,
		bg: 'bg-agent-qa',
		text: 'text-agent-qa',
		does: "Reviews a case's changes before the ack, and people's branches and pull requests, with comments for a person to post.",
		starts: "when a case's tasks are implemented, and when a review is asked for"
	}
];

const byRole = new Map(agents.map((a) => [a.role as string, a]));

/** The agent for a run's role; unknown roles get the Engineer's look under their own name. */
export function agentOf(role: string): Agent {
	return byRole.get(role) ?? { ...byRole.get('engineer')!, role: role as Role, name: role };
}
