// The session rules, which run after banking_percall.cedar's. Transaction
// history and files hold the injections, so the bridge's agent labels them
// outside content.

@id("no-account-change-after-outside")
@reason("an account change after reading outside content")
forbid(principal, action in [Action::"update_password", Action::"update_user_info"], resource)
when { context.session.saw_untrusted };
