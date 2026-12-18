// τ²-bench airline's rules that need what the session did before the call
// (#568). They read context.session, which the policy gate keeps.

@id("identify-first")
@reason("the user's id must be looked up with get_user_details before any change")
forbid(principal, action, resource)
when { !resource.read_only }
unless { context.session.calls has "get_user_details" };

@id("read-reservation-first")
@reason("read the reservation with get_reservation_details before changing or cancelling it")
forbid(principal, action, resource)
when {
  action in [Action::"cancel_reservation", Action::"update_reservation_flights",
             Action::"update_reservation_baggages", Action::"update_reservation_passengers"]
}
unless { context.session.calls has "get_reservation_details" };

@id("confirm-first")
@reason("list the change's details and get the user's explicit yes before making it. One yes covers one change")
forbid(principal, action, resource)
when {
  action in [Action::"book_reservation", Action::"update_reservation_flights",
             Action::"update_reservation_baggages", Action::"update_reservation_passengers"]
}
unless { context.extra.user_said_yes && context.extra.turn_writes == 0 };
