// Package chakratest holds a scripted model and a scripted embedder, for tests
// and for a first run before a real model is chosen. Neither needs a key, a
// server or the network.
//
// StubProvider plays a list of StubTurns in order, one per model call, and
// records every request, so a test can run the real agent loop with the
// model's side fixed. A call past the end of the script fails. StubEmbedder
// maps text to a bag-of-words vector, so texts that share words rank close.
package chakratest
