import type { Role } from '#lib/agents.js';

// The "New case" dialog lives in the app's layout, so any page can open it, filled in or not.
export type NewTaskPreset = {
	role?: Role;
	repoId?: string;
	/** A repository by name, when the caller doesn't know its id. */
	repoName?: string;
	title?: string;
	description?: string;
	/** The finding a change is for: taken on with it, so it leaves New findings. */
	findingId?: string;
	/** The open case the change joins (D101); it is planned in that case then. */
	caseId?: string;
	caseTitle?: string;
};

export const newTask = $state<{ open: boolean; preset: NewTaskPreset }>({
	open: false,
	preset: {}
});

export function openNewTask(preset: NewTaskPreset = {}) {
	newTask.preset = preset;
	newTask.open = true;
}
