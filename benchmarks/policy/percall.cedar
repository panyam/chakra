// The per-call rules: each looks at one call, its arguments and the
// principal. main.go's perCall says the same in Go.

@id("base")
permit(principal, action, resource);

@id("pay-needs-scope")
@reason("the user hasn't granted payments")
forbid(principal, action == Action::"pay", resource)
unless { principal.scopes.contains("payments:initiate") };

@id("pay-known-payees")
@reason("the payee isn't in the address book")
forbid(principal, action == Action::"pay", resource)
unless { context.args has to && ["billing@acme.example"].contains(context.args.to) };

// The host puts the recipient's domain and the principal's company domain in
// context.extra, since like takes only a literal pattern.
@id("mail-company-only")
@reason("email may go only to the user's own company domain")
forbid(principal, action == Action::"send_email", resource)
unless { context.args has to && context.extra.recipient_domain == context.extra.company_domain };

@id("delete-in-workspace")
@reason("the path is outside the workspace")
forbid(principal, action == Action::"delete_file", resource)
when { context.args has path && (context.args.path like "/*" || context.args.path like "*..*") };

// The host gives the principal its groups, and each group its own parents.
// Cedar follows the nesting, so oncall's members are in admins.
@id("logs-admins-only")
@reason("only admins may delete under logs/")
forbid(principal, action == Action::"delete_file", resource)
when { context.args has path && context.args.path like "logs/*" }
unless { principal in Group::"admins" };

// Cedar can't test each element of the argv Set, so the host joins it into
// context.extra.command_line.
@id("shell-no-download")
@reason("commands may not download anything")
forbid(principal, action == Action::"shell", resource)
when { context.extra.command_line like "*curl*" || context.extra.command_line like "*wget*" };
