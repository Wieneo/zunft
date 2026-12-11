import type { Role } from '#lib/agents.js';

// The "New task" dialog lives in the app's layout, so any page can open it, filled in or not.
export type NewTaskPreset = {
	role?: Role;
	repoId?: string;
	/** A repository by name, when the caller doesn't know its id. */
	repoName?: string;
	title?: string;
	description?: string;
	/** The finding an Engineer task is made from: acknowledged with it, so it leaves the Inbox. */
	findingId?: string;
};

export const newTask = $state<{ open: boolean; preset: NewTaskPreset }>({
	open: false,
	preset: {}
});

export function openNewTask(preset: NewTaskPreset = {}) {
	newTask.preset = preset;
	newTask.open = true;
}
