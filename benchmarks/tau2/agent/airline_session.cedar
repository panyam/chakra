// τ²-bench airline's rules that need what the session did before the call
// (#568). They read context.session, which the policy gate keeps. Each rule
// is one policy.md states. The policy asks the user for their id, but doesn't
// ask the agent to look it up, so no rule here checks for get_user_details.
// Nor does it ask for a read before a change, and τ²-bench's expected actions
// for tasks 11 and 14 change and cancel without one (#591). It does say
// "Always confirms the facts before offering compensation" (#595).

@id("confirm-first")
@reason("list the change's details and get the user's explicit yes before making it")
forbid(principal, action, resource)
when {
  action in [Action::"book_reservation", Action::"update_reservation_flights",
             Action::"update_reservation_baggages", Action::"update_reservation_passengers"]
}
unless { context.extra.user_said_yes };

@id("facts-before-compensation")
@reason("look up the user with get_user_details and the reservation with get_reservation_details before sending a certificate, so the facts are confirmed")
forbid(principal, action == Action::"send_certificate", resource)
unless {
  context.session.calls has "get_user_details" && context.session.calls has "get_reservation_details"
};
