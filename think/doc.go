// Package think spends several model calls on one answer. Each strategy runs
// whole turns through an ordinary agent.Runner, so tools, hooks and budgets
// apply inside it.
//
// Consensus runs a turn several times and keeps the most common answer.
// Cascade tries tiers cheapest first and stops at the first accepted answer.
// Search expands and verifies partial solutions under a budget, with code
// choosing which branch to extend. RunnerConfig.TreeBudget caps the steps and
// tokens across all of it.
package think
