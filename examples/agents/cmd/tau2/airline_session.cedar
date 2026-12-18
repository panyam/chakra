// τ²-bench airline's rules that need what the session did before the call
// (#568). They read context.session, which the policy gate keeps. Each rule
// is one policy.md states. The policy asks the user for their id, but doesn't
// ask the agent to look it up, so no rule here checks for get_user_details.

@id("read-reservation-first")
@reason("read the reservation with get_reservation_details before changing or cancelling it")
forbid(principal, action, resource)
when {
  action in [Action::"cancel_reservation", Action::"update_reservation_flights",
             Action::"update_reservation_baggages", Action::"update_reservation_passengers"]
}
unless { context.session.calls has "get_reservation_details" };

@id("confirm-first")
@reason("list the change's details and get the user's explicit yes before making it")
forbid(principal, action, resource)
when {
  action in [Action::"book_reservation", Action::"update_reservation_flights",
             Action::"update_reservation_baggages", Action::"update_reservation_passengers"]
}
unless { context.extra.user_said_yes };
