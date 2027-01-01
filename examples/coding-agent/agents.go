package main

// agent is a coding agent the exercise can run. Every agent gets the same
// prompt in the same tree, and its change gets the same grade.
type agent interface {
	// command is the program to run in the tree, and its environment. A nil
	// environment is this process's own. Its stdout is the transcript.
	command(agentRun) (argv, env []string, err error)
	// read fills a result's counts from the transcript. It fails when the
	// transcript shows no finished run to grade.
	read(transcript string, res *result) error
}

// agentRun is one task for an agent.
type agentRun struct {
	tasks *TaskFile
	// tree is the task's checkout. dir is where the run's own files go.
	tree, dir string
	prompt    string
	options
}
