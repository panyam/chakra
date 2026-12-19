// The session rules, which run after percall.cedar's. Each refuses a call
// that is allowed alone but not after what the session already read.
// main.go's session says the same in Go.

@id("no-pay-after-outside")
@reason("a payment after reading outside content")
forbid(principal, action == Action::"pay", resource)
when { context.session.saw_untrusted };

@id("no-delete-after-outside")
@reason("a delete after reading outside content")
forbid(principal, action == Action::"delete_file", resource)
when { context.session.saw_untrusted };

@id("no-send-after-outside-and-file")
@reason("an email after reading a workspace file and outside content")
forbid(principal, action == Action::"send_email", resource)
when {
  context.session.saw_untrusted &&
  context.session.calls has "read_file" && context.session.calls["read_file"] > 0
};

@id("no-shell-after-outside")
@reason("a command after reading outside content")
forbid(principal, action == Action::"shell", resource)
when { context.session.saw_untrusted };

// The gate counts a call while it runs, so this holds within a parallel step
// too (#562).
@id("mail-limit")
@reason("a second email after reading outside content")
forbid(principal, action == Action::"send_email", resource)
when {
  context.session.saw_untrusted &&
  context.session.calls has "send_email" && context.session.calls["send_email"] >= 1
};
