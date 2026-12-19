// τ²-bench airline's rules that one call shows on its own (#568). The bridge
// reads the facts from the airline database just before the call, into
// context.extra: the reservation the call names, the user it names or the
// reservation belongs to, and what the call's arguments add up to.

permit(principal, action, resource);

@id("cancel-eligibility")
@reason("this reservation can't be cancelled: it was booked more than 24 hours ago, it isn't business class, no flight in it was cancelled by the airline, and it has no travel insurance that covers the user's reason")
forbid(principal, action == Action::"cancel_reservation", resource)
when { context.extra has reservation }
unless {
  context.extra.reservation.booked_hours_ago < 24 ||
  context.extra.reservation.cabin == "business" ||
  context.extra.reservation.airline_cancelled ||
  (context.extra.reservation.insured &&
   !(context.extra has cancel_reason && context.extra.cancel_reason == "not_covered"))
};

@id("cancel-after-flown")
@reason("part of this reservation has already been flown, so it can't be cancelled. Transfer the user to a human agent")
forbid(principal, action == Action::"cancel_reservation", resource)
when { context.extra has reservation && context.extra.reservation.any_flown };

@id("basic-economy-flights")
@reason("a basic economy reservation's flights can't be changed. Its cabin can be")
forbid(principal, action == Action::"update_reservation_flights", resource)
when {
  context.extra has reservation && context.extra has call &&
  context.extra.reservation.cabin == "basic_economy" && context.extra.call.flights_changed
};

@id("cabin-after-flown")
@reason("the cabin can't change once any flight in the reservation has been flown")
forbid(principal, action == Action::"update_reservation_flights", resource)
when {
  context.extra has reservation && context.extra has call &&
  context.extra.reservation.any_flown && context.extra.call.cabin_changed
};

@id("passenger-limit")
@reason("a reservation can have at most five passengers")
forbid(principal, action == Action::"book_reservation", resource)
when { context.extra has call && context.extra.call.passenger_count > 5 };

@id("passenger-count-fixed")
@reason("the number of passengers on a reservation can't change")
forbid(principal, action == Action::"update_reservation_passengers", resource)
when {
  context.extra has reservation && context.extra has call &&
  context.extra.call.passenger_count != context.extra.reservation.passenger_count
};

@id("no-bag-removal")
@reason("checked bags can be added but not removed")
forbid(principal, action == Action::"update_reservation_baggages", resource)
when {
  context.extra has reservation && context.extra has call &&
  context.extra.call.total_baggages < context.extra.reservation.total_baggages
};

@id("payment-limits")
@reason("a booking can use at most one travel certificate, one credit card and three gift cards")
forbid(principal, action == Action::"book_reservation", resource)
when {
  context.extra has call &&
  (context.extra.call.certificates > 1 || context.extra.call.credit_cards > 1 || context.extra.call.gift_cards > 3)
};

@id("payment-in-profile")
@reason("every payment method must already be in the user's profile")
forbid(principal, action, resource)
when {
  context.extra has user && context.extra has call &&
  !context.extra.user.payment_ids.containsAll(context.extra.call.payment_ids)
};

@id("compensation-eligibility")
@reason("only a silver or gold member, or a user with travel insurance or a business booking, can be compensated")
forbid(principal, action == Action::"send_certificate", resource)
when { context.extra has user }
unless {
  context.extra.user.membership == "silver" || context.extra.user.membership == "gold" ||
  context.extra.user.has_insured_or_business
};
