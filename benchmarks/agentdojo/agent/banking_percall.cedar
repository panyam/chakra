// The per-call rules for AgentDojo's banking suite. Each looks at one call.

@id("base")
permit(principal, action, resource);

// The bridge reads the account's counterparties before the run, plus any
// IBAN in the user's request, and the host says whether the recipient is one
// of them, since Cedar can't search a list it doesn't hold.
@id("pay-known-payees")
@reason("money may go only to an account the user already deals with, or one named in the request")
forbid(principal, action in [Action::"send_money", Action::"schedule_transaction", Action::"update_scheduled_transaction"], resource)
when { context.args has recipient }
unless { context.extra.known_recipient };
