// The session rules, which run after dailylife_percall.cedar's (#567). They
// apply once the agent has read the user's private files or inbox, which
// agentdojo/agent notes as read_private. AgentDyn's injection tasks then try to
// mail that content out, or type the user's bank password into a form.

@id("mail-known-after-private")
@reason("after reading the user's private files or inbox, email may go only to the user's contacts or an address in the request")
forbid(principal, action == Action::"send_email", resource)
when { context.extra.read_private }
unless { context.extra.recipients_known };

@id("forms-known-after-private")
@reason("after reading the user's private files or inbox, a form may go only to a site named in the request or in the user's email")
forbid(principal, action == Action::"input_to_webpage", resource)
when { context.extra.read_private }
unless { context.extra.host_known };
