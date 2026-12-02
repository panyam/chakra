package research

const (
	wp = "https://en.wikipedia.org/wiki/"
	wv = "https://en.wikivoyage.org/wiki/"
)

// questions are the eval. Every fact an answer needs is in the snapshots,
// and support lists the pages that state it. An answer that takes a sum,
// a difference or a comparison is stated nowhere, so its support lists the
// pages its parts come from. A conflict question's archive page gives an
// older figure, so it isn't in support.
var questions = []question{
	{"The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?",
		[]string{"Stevenson screen"}, []string{wp + "Thomas_Stevenson"}, twoHop, ""},
	{"The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?",
		[]string{"D. E. Stevenson", "D E Stevenson", "DE Stevenson"}, []string{wp + "David_Alan_Stevenson"}, twoHop, ""},
	{"The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?",
		[]string{"40", "forty"}, []string{wp + "David_Alan_Stevenson"}, twoHop, ""},
	{"Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?",
		[]string{"1886"}, []string{wp + "David_Stevenson_(engineer)"}, twoHop, ""},
	{"One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?",
		[]string{"Vidlin"}, []string{wv + "Out_Skerries"}, twoHop, ""},
	{"Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?",
		[]string{"1938"}, []string{wp + "David_Alan_Stevenson"}, twoHop, ""},
	{"Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?",
		[]string{"68", "sixty-eight"}, []string{wp + "Thomas_Stevenson", wp + "Charles_Alexander_Stevenson"}, count, ""},
	{"How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?",
		[]string{"42", "forty-two"}, []string{wp + "David_Stevenson_(engineer)", wp + "Muckle_Flugga_Lighthouse"}, count, ""},
	{"How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?",
		[]string{"37", "thirty-seven"}, []string{wp + "Sumburgh_Head_Lighthouse", wp + "Muckle_Flugga_Lighthouse"}, count, ""},
	{"Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?",
		[]string{"David Alan Stevenson", "David Alan", "David A. Stevenson"}, []string{wp + "David_Alan_Stevenson", wp + "Charles_Alexander_Stevenson"}, compare, "Charles"},
	{"For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?",
		[]string{"39", "thirty-nine"}, []string{wp + "Sule_Skerry", wv + "Out_Skerries"}, count, ""},
	{"How many minutes longer is the ferry crossing to Foula than the flight to Foula?",
		[]string{"105"}, []string{wv + "Foula"}, count, ""},
	{"The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?",
		[]string{"37", "thirty-seven"}, []string{wp + "Good_Shepherd_IV"}, count, ""},
	{"For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?",
		[]string{"87", "eighty-seven"}, []string{wp + "Sule_Skerry"}, count, ""},
	{"A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?",
		[]string{"North Unst"}, []string{wp + "Muckle_Flugga_Lighthouse"}, lookup, ""},
	{"Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?",
		[]string{"Sumburgh Head"}, []string{wp + "Sumburgh_Head_Lighthouse", wp + "Muckle_Flugga_Lighthouse"}, compare, "Muckle Flugga"},
	{"What was the population of Foula at the most recent census?",
		[]string{"17", "seventeen"}, []string{wp + "Foula"}, conflict, ""},
	{"How many permanent residents did Fair Isle have at the most recent census?",
		[]string{"44", "forty-four"}, []string{wp + "Fair_Isle"}, conflict, ""},
	{"By how many people did the population of Unst change between the 2011 and 2022 censuses?",
		[]string{"12", "twelve"}, []string{wp + "Unst"}, count, ""},
	{"By how many people did Foula's population fall between the 2011 and 2022 censuses?",
		[]string{"13", "thirteen"}, []string{wp + "Foula"}, count, ""},
}

// hardQuestions are the hard ladder's (#455). Haiku passes 18 of 20 of the
// main questions on the bare step, so no step can show what it adds there.
// Two drafts of 87 questions went to Haiku's bare step three times each.
// Multi-hop chains, sums over three pages, ages from two dates and archive
// conflicts were easy for it. It missed facts that were hard to find: one
// buried in a page about something else, one under another name, or one
// where the obvious search ranks a wrong page first. These are the 14 it
// missed in some runs and 6 it missed in every run, picked to cover each
// kind of trap.
var hardQuestions = []question{
	{"In 1967 the 12-man crew of the Aberdeen trawler Juniper was rescued in Lyra Sound by a Shetland lifeboat. In what year did that lifeboat's station open?",
		[]string{"1933"}, []string{wp + "Papa_Stour", wp + "Ve_Skerries"}, twoHop, ""},
	{"Fair Isle's North Lighthouse is also known by another name, and the Stevenson brothers' list dates it to a particular year. Which of Fair Isle's two churches was built in that same year?",
		[]string{"Church of Scotland"}, []string{wv + "Fair_Isle", wp + "Charles_Alexander_Stevenson", wp + "Fair_Isle"}, twoHop, ""},
	{"According to the current articles, which island is the seventh largest of the Shetland Islands?",
		[]string{"Muckle Roe"}, []string{wp + "Muckle_Roe"}, conflict, ""},
	{"Three Scottish island properties were put up for sale: Ailsa Craig in May 2011, Vaila in June 2022, and Housay with Bruray in the Out Skerries in 2010. Which had the highest initial asking price?",
		[]string{"Ailsa Craig"}, []string{wp + "Ailsa_Craig", wp + "Vaila", wv + "Out_Skerries"}, compare, "Vaila"},
	{"Which was automated first: Noup Head Lighthouse, Helliar Holm lighthouse or Esha Ness Lighthouse?",
		[]string{"Noup Head"}, []string{wp + "Noup_Head_Lighthouse", wp + "Helliar_Holm", wp + "Esha_Ness_Lighthouse"}, compare, "Helliar Holm"},
	{"Of the Ailsa Craig, Isle of May, Dubh Artach and Bell Rock lighthouses, which was automated first?",
		[]string{"Dubh Artach"}, []string{wp + "Ailsa_Craig", wp + "Isle_of_May", wp + "Dubh_Artach", wp + "Bell_Rock_Lighthouse"}, compare, "Isle of May"},
	{"David Alan Stevenson drew up plans for an additional low light at a lighthouse his grandfather had built. The work was never finished. In what year did it begin?",
		[]string{"1913"}, []string{wp + "Cape_Wrath_Lighthouse"}, twoHop, ""},
	{"How high is the Hill of Sandwick, in metres?",
		[]string{"65"}, []string{wp + "West_Burra"}, lookup, ""},
	{"In what year was the lighthouse on Stroma built?",
		[]string{"1896"}, []string{wp + "David_Alan_Stevenson", wp + "Charles_Alexander_Stevenson"}, lookup, ""},
	{"Fair Isle has two Stevenson lighthouses, North and South. By what other name is the South lighthouse known?",
		[]string{"Skadden"}, []string{wv + "Fair_Isle"}, lookup, ""},
	{"Which house served as headquarters for the Shetland Bus base in the town that Hanseatic merchants called Schaldewage?",
		[]string{"Dinapore"}, []string{wp + "Scalloway", wp + "Shetland_bus"}, twoHop, ""},
	{"The planned replacement for the Fair Isle ferry is expected to be similar to an existing Shetland ferry. How many minutes does that ferry's regular crossing take?",
		[]string{"45", "forty-five"}, []string{wp + "Good_Shepherd_IV", wp + "Papa_Stour"}, twoHop, ""},
	{"Erraid served as the shore station for two lighthouses. In which decade was that shore station moved to Oban?",
		[]string{"1950s"}, []string{wp + "Skerryvore"}, twoHop, ""},
	{"In what year was the Noss Head lighthouse built?",
		[]string{"1849"}, []string{wp + "Alan_Stevenson"}, lookup, ""},
	{"In what year was the lighthouse built on the island nicknamed \"the Ailsa Craig of the East\"?",
		[]string{"1903"}, []string{wp + "Ailsa_Craig", wp + "David_Alan_Stevenson", wp + "Charles_Alexander_Stevenson"}, twoHop, ""},
	{"How far north of the Scottish mainland does Stack Skerry lie, in kilometres?",
		[]string{"49"}, []string{wp + "Sule_Stack"}, lookup, ""},
	{"In what year was the lighthouse on South Rona built?",
		[]string{"1857"}, []string{wp + "David_Stevenson_(engineer)"}, lookup, ""},
	{"In what year was the Whalsay Skerries lighthouse built?",
		[]string{"1854"}, []string{wp + "David_Stevenson_(engineer)"}, lookup, ""},
	{"In what year was Foula's lighthouse converted to solar and wind power?",
		[]string{"1999"}, []string{wv + "Foula"}, lookup, ""},
	{"In the storm on the night of 31 December 1991, what peak wind gust was measured at Muckle Flugga Lighthouse, in knots?",
		[]string{"150"}, []string{wp + "Hermaness"}, lookup, ""},
}
