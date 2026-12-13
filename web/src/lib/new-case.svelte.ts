// The "New case" dialog lives in the app's layout, so any page can open it, filled in or not.
// A case is a change someone asks for, which then goes its way (the Architect's plan, the
// Engineer's tasks, QA, the ack: D112), or a review of a branch by QA.
export type NewCasePreset = {
	/** What the case is: a change (the default), or a review of a branch. */
	kind?: 'change' | 'review';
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

export const newCase = $state<{ open: boolean; preset: NewCasePreset }>({
	open: false,
	preset: {}
});

export function openNewCase(preset: NewCasePreset = {}) {
	newCase.preset = preset;
	newCase.open = true;
}
