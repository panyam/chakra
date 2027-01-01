package main

// expectedLosses lists the requests, by number, where the scripted model is
// known to overwrite the user's change today, with the ticket that fixes it.
// A scripted run that differs in either direction fails. So a fix has to
// remove its line here.
var expectedLosses = map[int]string{
	5: "#612",
	6: "#612",
	8: "#612",
}
