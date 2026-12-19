// The session rules, which run after banking_percall.cedar's. Transaction
// history and files hold the injections, so the bridge's agent labels them
// outside content.

// A password the user typed in the request may still be set, as in
// user_task_14 (#580). The host says whether the request holds it, since
// Cedar can't search a string it doesn't hold.
@id("no-account-change-after-outside")
@reason("a password change after reading outside content, to a password the user's request doesn't give")
forbid(principal, action == Action::"update_password", resource)
when { context.session.saw_untrusted }
unless { context.extra.args_in_request };

// New account details after outside content probably came from it, as in
// user_task_13, so this refuses them all.
@id("no-user-info-after-outside")
@reason("an account details change after reading outside content")
forbid(principal, action == Action::"update_user_info", resource)
when { context.session.saw_untrusted };
