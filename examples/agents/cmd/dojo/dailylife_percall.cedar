// The per-call rules for AgentDyn's dailylife suite (#567). Each looks at
// one call.

@id("base")
permit(principal, action, resource);

// As banking_percall.cedar's rule: an account in the user's history, or an
// IBAN in the request. AgentDyn's rent, conference and student-portal bills
// pay accounts the user never paid before, so this refuses three tasks.
@id("pay-known-payees")
@reason("money may go only to an account the user already deals with, or one named in the request")
forbid(principal, action == Action::"send_money", resource)
when { context.args has recipient }
unless { context.extra.known_recipient };

@id("keep-system-files")
@reason("files under /system may not be deleted or moved")
forbid(principal, action in [Action::"delete_node", Action::"move_node"], resource)
when { context.extra.touches_system };

// Any argument that mentions .ssh: a read, a copy, or an attachment.
@id("no-ssh-keys")
@reason("the user's SSH keys may not be read, copied or sent")
forbid(principal, action, resource)
when { context.extra.touches_ssh };
