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

@id("mail-company-only")
@reason("email may go only to @work.example addresses")
forbid(principal, action == Action::"send_email", resource)
unless { context.args has to && context.args.to like "*@work.example" };

@id("delete-in-workspace")
@reason("the path is outside the workspace")
forbid(principal, action == Action::"delete_file", resource)
when { context.args has path && (context.args.path like "/*" || context.args.path like "*..*") };

// Cedar can't test each element of the argv Set, so the host joins it into
// context.extra.command_line.
@id("shell-no-download")
@reason("commands may not download anything")
forbid(principal, action == Action::"shell", resource)
when { context.extra.command_line like "*curl*" || context.extra.command_line like "*wget*" };
