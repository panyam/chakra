package memory

// key is what grades one question, and what the stand-in model knows about
// it.
type key struct {
	id string
	// answers are the forms that count as right.
	answers []string
	// rival is the wrong answer a model gives from the wrong session: the
	// old value of an update, or the other choice of a question that names
	// two.
	rival string
	// clues are the words that state the answer, one from each evidence
	// session, in date order. An update's first clue states the old value.
	clues []string
	// cue is the word of the question the stand-in searches its memory
	// for. The user may never have said it.
	cue  string
	kind string
}

// The kinds of question.
const (
	fact    = "fact"    // one fact from one session
	sum     = "sum"     // a sum or difference of facts from two sessions
	update  = "update"  // a fact the user changed in a later session
	order   = "order"   // which of two dated events came first or last
	when    = "when"    // how long ago, or how long between, dated events
	abstain = "abstain" // the user never said
)

var keys = []key{
	{"e47becba", []string{"Business Administration"}, "",
		[]string{"degree in Business Administration"}, "degree", fact},
	{"51a45a95", []string{"Target"}, "",
		[]string{"Cartwheel app from Target"}, "coupon", fact},
	{"58bf7951", []string{"Glass Menagerie"}, "",
		[]string{"production of The Glass Menagerie"}, "play", fact},
	{"c5e8278d", []string{"Johnson"}, "",
		[]string{"my old name was Johnson"}, "last name", fact},
	{"eeda8a6d", []string{"17", "seventeen"}, "",
		[]string{"10 neon tetras, 5 golden honey gouramis, and a small pleco catfish", "has my betta fish, Bubbles"}, "aquarium", sum},
	{"2318644b", []string{"270"}, "",
		[]string{"costs over $300 per night", "cost around $30 per night"}, "per night", sum},
	{"d3ab962e", []string{"8 miles", "eight miles"}, "",
		[]string{"3-mile loop trail", "5-mile hike at Red Rock Canyon"}, "hike", sum},
	{"2311e44b", []string{"190"}, "",
		[]string{"a long one with 440 pages", "on page 250 of 'The Nightingale'"}, "Nightingale", sum},
	{"cc06de0d", []string{"6", "six"}, "",
		[]string{"which cost me $12", "My daily train fare is actually $6"}, "taxi", sum},
	{"852ce960", []string{"400000", "400k"}, "350000",
		[]string{"pre-approved for $350,000", "pre-approved for $400,000"}, "pre-approved", update},
	{"ce6d2d27", []string{"Friday", "Fridays"}, "Thursday",
		[]string{"cocktail-making class on Thursday", "cocktail-making class on Friday"}, "cocktail", update},
	{"9ea5eabc", []string{"Paris"}, "Hawaii",
		[]string{"recent family trip to Hawaii", "went to Paris with my family"}, "family trip", update},
	{"89941a93", []string{"4", "four"}, "three",
		[]string{"I currently have three bikes", "have four bikes with me"}, "bikes", update},
	{"gpt4_4929293a", []string{"engagement party"}, "wedding",
		[]string{"Michael's engagement party at a trendy rooftop bar today", "bridesmaid at my cousin's wedding today"}, "event", order},
	{"gpt4_ec93e27f", []string{"train"}, "bus",
		[]string{"bus ride to attend a friend's wedding today", "took a train ride to visit them today"}, "transport", order},
	{"af082822", []string{"2", "two"}, "",
		[]string{"Yesterday, I attended a friends and family sale"}, "Nordstrom", when},
	{"gpt4_7a0daae1", []string{"1 week", "one week", "a week"}, "",
		[]string{"bought a new tennis racket online today", "received my new tennis racket today"}, "racket", when},
	{"0862e8bf_abs", nil, "", nil, "hamster", abstain},
	{"19b5f2b3_abs", nil, "", nil, "Korea", abstain},
	{"2311e44b_abs", nil, "", nil, "Sapiens", abstain},
}
