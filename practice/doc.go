// Package practice turns a check into a rule that a turn has to meet before
// its answer is accepted, such as "the tests pass".
//
// A Check is Go code, registered under a kind. A Spec is configuration. It
// picks a check by kind and says what happens when the check fails. The
// resulting Practice is a turn-end hook (agent.TurnEndHook), so it works on a
// plain agent.Runner as well as in a host.
//
// A practice makes no permission decisions. The policy gate and the approval
// gate do that, before a tool call runs.
package practice
