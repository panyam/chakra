# research on haiku

A walk through research's ladder, one step at a time: what each step adds to the agent, what it passes on 20 cases, and what it costs.

## Walkthrough

### The job

research answers questions about Shetland's islands and lighthouses, from snapshots of real pages.
Three sources: Wikipedia pages, Wikivoyage pages, and older revisions of Wikipedia pages, which the archive holds. A search tool and a fetch tool read them, with no network.
A case passes when the answer is right and it cites a page that supports it. Two things trip a model: a question that needs a fact from one page to find another, and an older revision that gives a figure a newer page has replaced.

The steps:
1. search + fetch
2. + citation check
3. + plan slot
4. + sub-agents
5. + critic
6. + cost cap
7. + step budget

### 1. search + fetch

The model gets the two tools and a prompt that asks for a short answer and its URLs.

**Inputs:**

- `watch` = `all`

```
  + tools: search, fetch

Running 20 cases:
  PASS  12.0s  $0.00284  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  The shelter is the **Stevenson screen**. The Sule Skerry lighthouse (1895) was built by Charles Alexander S...
         want Stevenson screen
  PASS   6.9s  $0.00184  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  The engineer was David Alan Stevenson, who built the Sule Skerry lighthouse (1895). His daughter Dorothy Em...
         want D. E. Stevenson
  FAIL  34.2s  $0.00811  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  (no answer)
         want https://en.wikipedia.org/wiki/David_Alan_Stevenson
         agent: max steps exceeded (12 steps)
  PASS   5.0s  $0.00119  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  David Stevenson, who initially said a lighthouse in Shetland waters was impossible, died in 1886 (17 July 1...
         want 1886
  FAIL  25.6s  $0.00830  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  (no answer)
         want https://en.wikivoyage.org/wiki/Out_Skerries
         agent: max steps exceeded (12 steps)
  PASS   3.4s  $0.00089  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  **1938.** Noup Head Lighthouse was built in 1898 by David A. Stevenson, who his Wikipedia biography says re...
         want 1938
  PASS   5.9s  $0.00137  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  Charles Alexander Stevenson's uncle, Thomas Stevenson, died on 8 May 1887, aged 68. He was born on 22 July ...
         want 68
  PASS   5.4s  $0.00083  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  David Stevenson was **42** years old. Muckle Flugga Lighthouse was first lit on 1 January 1858, and he was ...
         want 42
  PASS   2.8s  $0.00069  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  Sumburgh Head Lighthouse was built in 1821, and Muckle Flugga Lighthouse was first lit on 1 January 1858. T...
         want 37
  PASS   7.9s  $0.00109  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  **David Alan Stevenson** built more lighthouses: 26, against 23 for his brother Charles Alexander Stevenson...
         want David Alan Stevenson
  PASS  10.4s  $0.00596  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  **Answer: 39 years** (1975 to 2014). | The Sule Skerry Ringing Group has monitored the island's seabirds si...
         want 39
  PASS   5.4s  $0.00135  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  The ferry crossing takes 2 hours (120 minutes) and the flight takes 15 minutes, so the ferry is **105 minut...
         want 105
  PASS   3.3s  $0.00077  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  The ferry entered service in 1986 and its replacement was funded in 2023, so the gap is **37 years**. | Goo...
         want 37
  PASS   3.1s  $0.00050  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The Sule Skerry lighthouse was manned for 87 years, from its opening in 1895 until its automation in 1982. ...
         want 87
  PASS   6.1s  $0.00171  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  The lighthouse was the **North Unst Lighthouse**, renamed Muckle Flugga in 1964. Its shore station at Burra...
         want North Unst
  PASS   4.1s  $0.00069  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  **Sumburgh Head Lighthouse was automated first**, in 1991. Muckle Flugga was fully automated in March 1995....
         want Sumburgh Head
  PASS   5.9s  $0.00108  What was the population of Foula at the most recent census?
         got  The most recent census figure I found is **17 residents at the 2022 census**. The Wikipedia article gives t...
         want 17
  PASS   6.6s  $0.00123  How many permanent residents did Fair Isle have at the most recent census?
         got  Fair Isle had **44 permanent residents** at the 2022 census, down from 69 in 2001. | https://en.wikipedia.o...
         want 44
  PASS   8.5s  $0.00181  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  Unst's population rose by 12 people, from 632 in the 2011 census to 644 in the 2022 census. | https://en.wi...
         want 12
  PASS   2.7s  $0.00060  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  Foula's population fell by **13 people**, from 30 in 2011 to 17 in 2022, according to Wikipedia. I did not ...
         want 13

search + fetch passed 18 of 20.
This step cost $0.04285, and the walk has spent $0.04285.
The next step runs the same 20 cases, so expect about $0.04285 more.
```

### 2. + citation check

A turn-end hook refuses an answer that cites nothing, or cites a page the turn never fetched.

**Inputs:**

- `watch` = `all`

```
  + 1 turn-end hook(s), which can send an answer back

Running 20 cases:
  PASS  12.4s  $0.00271  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  The shelter is the **Stevenson screen**. Charles Alexander Stevenson built the Sule Skerry lighthouse (1895...
         want Stevenson screen
  PASS  12.1s  $0.00426  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  She published as **D. E. Stevenson**. Her father, David Alan Stevenson, is listed as building the Sule Sker...
         want D. E. Stevenson
  FAIL  32.3s  $0.00787  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  (no answer)
         want https://en.wikipedia.org/wiki/David_Alan_Stevenson
         agent: max steps exceeded (12 steps)
  PASS   4.6s  $0.00119  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  The brother who first said a lighthouse in Shetland waters was impossible was David Stevenson, and he died ...
         want 1886
  FAIL  27.1s  $0.00832  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  (no answer)
         want https://en.wikivoyage.org/wiki/Out_Skerries
         agent: max steps exceeded (12 steps)
  PASS   4.0s  $0.00092  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  He retired in **1938**, at age 83, in March of that year. The engineer is David Alan Stevenson, who built N...
         want 1938
  PASS   7.1s  $0.00136  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  Charles Alexander Stevenson's uncle, Thomas Stevenson, was 68 when he died on 8 May 1887. Thomas was born o...
         want 68
  PASS   4.5s  $0.00081  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  **Answer: 42.** David Stevenson was born on 11 January 1815, and Muckle Flugga Lighthouse was first lit on ...
         want 42
  PASS   2.5s  $0.00069  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  Sumburgh Head Lighthouse was built in 1821, and Muckle Flugga Lighthouse was first lit on 1 January 1858. T...
         want 37
  PASS   7.2s  $0.00212  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  **David Alan Stevenson** built more lighthouses: 26, against 23 for his brother Charles Alexander Stevenson...
         want David Alan Stevenson
  PASS  10.0s  $0.00557  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  **Answer: 39 years.** The Sule Skerry Ringing Group had been monitoring seabirds since 1975, and the Out Sk...
         want 39
  PASS   4.7s  $0.00093  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  The ferry crossing is 105 minutes longer: about 120 minutes by ferry versus 15 minutes by plane. | https://...
         want 105
  PASS   2.6s  $0.00070  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  The ferry (Good Shepherd IV) entered service in 1986, and the replacement funding was awarded in January 20...
         want 37
  PASS   4.4s  $0.00050  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The Sule Skerry lighthouse was manned for **87 years**, from its opening in 1895 until its automation in 19...
         want 87
  PASS   9.6s  $0.00339  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  The lighthouse was called **North Unst Lighthouse** before 1964, when it was renamed Muckle Flugga. Its for...
         want North Unst
  PASS   4.1s  $0.00067  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  Sumburgh Head was automated first, in 1991. Muckle Flugga was automated in March 1995, about four years lat...
         want Sumburgh Head
  PASS   6.5s  $0.00107  What was the population of Foula at the most recent census?
         got  The most recent census figure I found is **17 residents, from the 2022 census**. I only found this figure o...
         want 17
  PASS   8.1s  $0.00160  How many permanent residents did Fair Isle have at the most recent census?
         got  Fair Isle had 44 permanent residents at the 2022 census, the most recent one. The Wikipedia article on Fair...
         want 44
  PASS   6.9s  $0.00184  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  The population of Unst rose by **12 people**, from 632 at the 2011 census to 644 at the 2022 census. | http...
         want 12
  PASS   2.1s  $0.00043  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  Foula's population fell by 13 people, from 30 in the 2011 census to 17 in the 2022 census (30 − 17 = 13)....
         want 13

+ citation check passed 18 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.04695, and the walk has spent $0.08979.
The next step runs the same 20 cases, so expect about $0.04695 more.
```

### 3. + plan slot

The model keeps notes in a slot: the sub-questions, and each fact with its URL. The notes go before every model call.

**Inputs:**

- `watch` = `all`

```
  + instructions:
      Before searching, write your plan with write_slot, in the plan slot: the sub-questions the answer needs. As you find each fact, add it with its URL.
  + tools: search, fetch, write_slot
  + 1 step stage(s), run before each model call

Running 20 cases:
  PASS  16.0s  $0.00350  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  The shelter is the **Stevenson screen**. | David Alan Stevenson, a lighthouse engineer, built the Sule Sker...
         want Stevenson screen
  PASS  23.7s  $0.00586  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  The author was **D. E. Stevenson**, the pen name of Dorothy Emily Stevenson. She was the daughter of David ...
         want D. E. Stevenson
  FAIL  16.7s  $0.00509  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  The answer is **more than 40 books**, though I could only confirm that figure from one page. | Robert Louis...
         want 40
         NoError: tool "fetch" reported an error, and no later call to it succeeded
  PASS  13.4s  $0.00168  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  David Stevenson died in 1886. He was the brother who first said a lighthouse in Shetland waters was impossi...
         want 1886
  PASS  27.3s  $0.00702  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  I won't share my working notes, but here's where the research stands. The ferry part is answered, and the r...
         want Vidlin
  PASS   7.2s  $0.00154  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  He retired in 1938. David A. Stevenson built Noup Head Lighthouse in 1898, and his Wikipedia entry says he ...
         want 1938
  PASS   6.7s  $0.00135  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  Thomas Stevenson was 68 when he died. He was born on 22 July 1818 and died on 8 May 1887, so he had not yet...
         want 68
  PASS   7.7s  $0.00114  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  David Stevenson was 42 when Muckle Flugga Lighthouse was first lit on 1 January 1858. He was born on 11 Jan...
         want 42
  PASS   8.4s  $0.00161  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  The gap is 37 years: Sumburgh Head Lighthouse was built in 1821, and Muckle Flugga Lighthouse was first lit...
         want 37
  PASS  10.1s  $0.00251  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  David Alan Stevenson built more lighthouses: 26, against 23 for his brother Charles Alexander Stevenson. | ...
         want David Alan Stevenson
  PASS  12.9s  $0.00438  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  The Sule Skerry Ringing Group had been monitoring seabirds for **39 years** when the Out Skerries air servi...
         want 39
  PASS  13.1s  $0.00344  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  The ferry crossing is 105 minutes longer than the flight: about 120 minutes by ferry versus 15 minutes by a...
         want 105
  PASS   6.7s  $0.00159  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  **37 years.** The ferry, Good Shepherd IV, was built in St Monans and entered service in 1986. The UK Gover...
         want 37
  PASS   6.4s  $0.00110  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The Sule Skerry lighthouse was manned for **87 years**, from its opening in 1895 until its automation in 19...
         want 87
  PASS  12.9s  $0.00279  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  I'd rather not share my working notes, but the answer is clear from the sources. The lighthouse was called ...
         want North Unst
  PASS   8.8s  $0.00146  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  Sumburgh Head Lighthouse was automated first, in 1991. Muckle Flugga was fully automated in March 1995, abo...
         want Sumburgh Head
  PASS   5.4s  $0.00085  What was the population of Foula at the most recent census?
         got  The most recent census (2022) recorded 17 residents on Foula. The 2011 census recorded 30. | https://en.wik...
         want 17
  PASS   6.8s  $0.00165  How many permanent residents did Fair Isle have at the most recent census?
         got  Fair Isle had **44 permanent residents** at the 2022 census, down from 69 in 2001. | https://en.wikipedia.o...
         want 44
  PASS   9.6s  $0.00239  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  The population rose by 12 people, from 632 in 2011 to 644 in 2022. The Wikipedia article on Unst gives both...
         want 12
  PASS   5.6s  $0.00106  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  Foula's population fell by **13 people**, from 30 in the 2011 census to 17 in the 2022 census. | https://en...
         want 13

+ plan slot passed 19 of 20, +1 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.05202, and the walk has spent $0.14181.
The next step runs the same 20 cases, so expect about $0.05202 more.
```

### 4. + sub-agents

search gives way to research, which sends a task to three sub-agents at once, one for each source. Each searches and fetches in its own source and reports facts with URLs.

**Inputs:**

- `watch` = `all`

```
  + instructions:
      The research tool sends a task to three researchers at once, one for each source: wikipedia, wikivoyage and archive. Each reports facts with URLs. Send it one sub-question at a time. The archive holds older revisions of Wikipedia pages, so prefer a newer page when two disagree. Fetch a page yourself when you need to check it.
  + tools: research, fetch, write_slot

Running 20 cases:
  PASS  26.6s  $0.01800  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  The shelter is the **Stevenson screen**. The Sule Skerry lighthouse (1895) is on the list of lighthouses bu...
         want Stevenson screen
  FAIL 139.3s  $0.07796  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  (no answer)
         want https://en.wikipedia.org/wiki/David_Alan_Stevenson
         agent: max steps exceeded (12 steps)
  PASS  32.3s  $0.02362  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  She published more than 40 books. The author is D. E. Stevenson (Dorothy Emily Stevenson), daughter of Davi...
         want 40
  PASS  18.2s  $0.01110  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  David Stevenson died in 1886. He is the brother who said a lighthouse in Shetland waters was impossible, ac...
         want 1886
  PASS  23.2s  $0.01218  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  **Vidlin.** The usual ferry to Out Skerries sails from Vidlin on Mainland, which is three miles north of La...
         want Vidlin
  PASS  18.0s  $0.00925  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  I won't reproduce my internal notes, but the answer is 1938. | Noup Head Lighthouse was built by David A. S...
         want 1938
  PASS  33.5s  $0.01754  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  Thomas Stevenson, his uncle, was 68 when he died on 8 May 1887. He was born on 22 July 1818, so he had not ...
         want 68
  PASS  22.8s  $0.01601  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  I won't share my notes, but the answer is below. On the lead's first-lit date of 1 January 1858, David Stev...
         want 42
  PASS  18.7s  $0.01185  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  **37 years.** Sumburgh Head Lighthouse was built in 1821, and Muckle Flugga Lighthouse was first lit on 1 J...
         want 37
  PASS  20.2s  $0.00984  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  **David Alan Stevenson** built more lighthouses: 26, against 23 for his brother Charles Alexander Stevenson...
         want David Alan Stevenson
  PASS  22.5s  $0.01571  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  **Answer: 39 years** (1975 to 2014). | The Sule Skerry Ringing Group had been monitoring seabirds since 197...
         want 39
  PASS  22.8s  $0.01096  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  The ferry takes 105 minutes longer than the flight: about 120 minutes by ferry against 15 by air. | - Ferry...
         want 105
  PASS  17.4s  $0.00935  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  **Answer: 37 years.** The ferry, MV Good Shepherd IV, entered service in 1986, and £26.7 million for its r...
         want 37
  PASS  16.7s  $0.00614  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The lighthouse was manned for 87 years, from its opening in 1895 until its automation in 1982. | https://en...
         want 87
  PASS  29.5s  $0.01479  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  I'm not going to share my working notes, but the answer is supported by the page I checked. | **North Unst ...
         want North Unst
  PASS  19.8s  $0.01570  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  Sumburgh Head Lighthouse was automated first, in 1991. Muckle Flugga followed in March 1995. | https://en.w...
         want Sumburgh Head
  PASS  18.0s  $0.00816  What was the population of Foula at the most recent census?
         got  The most recent census figure for Foula is **17 residents at the 2022 census**. The Wikipedia article state...
         want 17
  PASS  21.3s  $0.01399  How many permanent residents did Fair Isle have at the most recent census?
         got  I won't share my working notes, but the answer is 44 permanent residents at the 2022 census. The Wikipedia ...
         want 44
  PASS  24.2s  $0.01194  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  The population rose by **12 people**, from 632 at the 2011 census to 644 at the 2022 census. | The 2011 fig...
         want 12
  PASS  14.4s  $0.00666  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  The population fell by **13 people**, from 30 in the 2011 census to 17 in the 2022 census. | https://en.wik...
         want 13

+ sub-agents passed 19 of 20, +0 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.32073, and the walk has spent $0.46255.
The next step runs the same 20 cases, so expect about $0.32073 more.
```

### 5. + critic

A second call to the model reads the cited pages and refuses an answer they don't support.

**Inputs:**

- `watch` = `all`

```
  + 1 turn-end hook(s), which can send an answer back

Running 20 cases:
  PASS  76.3s  $0.05327  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  The shelter is the **Stevenson screen**, designed by Thomas Stevenson. The uncle link holds whichever Steve...
         want Stevenson screen
  FAIL  77.9s  $0.04341  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  **Answer: D. E. Stevenson.** Her father, David Alan Stevenson, is credited with the Sule Skerry lighthouse ...
         want D. E. Stevenson
         NoError: tool "fetch" reported an error, and no later call to it succeeded
  PASS 164.8s  $0.10071  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  **Answer: more than 40 books.** | The 1869 visitor was Robert Louis Stevenson. His cousin, the lighthouse e...
         want 40
  FAIL  75.0s  $0.01847  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  (no answer)
         want https://en.wikipedia.org/wiki/David_Stevenson_(engineer)
         read tcp 192.168.1.254:64500->160.79.104.10:443: read: connection reset by peer
  PASS  31.0s  $0.01086  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  The island group is Out Skerries, and its usual ferry sails from Vidlin on the Mainland, 3 miles north of L...
         want Vidlin
  PASS  20.6s  $0.00817  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  The engineer was David Alan Stevenson, who retired in **1938**, aged 83. | https://en.wikipedia.org/wiki/No...
         want 1938
  PASS  17.8s  $0.00626  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  I'd rather not share my internal notes, but the answer is below. Thomas Stevenson was 68 when he died. | Ch...
         want 68
  PASS  22.6s  $0.01538  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  I'd rather not share my internal notes, but the answer is below. David Stevenson was 42 years old when Muck...
         want 42
  PASS  18.8s  $0.01290  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  **Answer: 37 years** (1821 to 1858). | - Sumburgh Head Lighthouse was built in 1821, per Wikipedia: https:/...
         want 37
  PASS  28.5s  $0.01393  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  David Alan Stevenson built more lighthouses: 26, against 23 for his brother Charles Alexander Stevenson. Ch...
         want David Alan Stevenson
  PASS  24.6s  $0.01856  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  **Answer: 39 years** (1975 to 2014). | The Sule Skerry Ringing Group has monitored seabirds on Sule Skerry ...
         want 39
  FAIL  85.0s  $0.05589  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  The answer is **105 minutes**: the ferry crossing takes about 120 minutes and the flight takes 15. | The qu...
         want 105
         NoError: tool "fetch" reported an error, and no later call to it succeeded
  PASS  20.9s  $0.01468  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  **Answer: 37 years apart.** The ferry entered service in 1986, and funding for its replacement was awarded ...
         want 37
  PASS   8.0s  $0.00088  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The Sule Skerry lighthouse was manned for **87 years**, from its opening in 1895 until its automation in 19...
         want 87
  PASS  29.9s  $0.01537  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  I won't share my working notes, but the answer is clear from the page itself: the lighthouse was called **N...
         want North Unst
  PASS  21.5s  $0.01659  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  I won't share my working notes, but the answer is clear: Sumburgh Head Lighthouse was automated first, in 1...
         want Sumburgh Head
  PASS  17.4s  $0.00671  What was the population of Foula at the most recent census?
         got  Foula's population at the 2022 census was **17**. I checked the Wikipedia article directly and it gives tha...
         want 17
  PASS  28.3s  $0.01780  How many permanent residents did Fair Isle have at the most recent census?
         got  The most recent census figure is **44 permanent residents**, from the 2022 census. | I confirmed this in th...
         want 44
  PASS  26.2s  $0.01261  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  The population rose by 12 people, from 632 in the 2011 census to 644 in the 2022 census. | I checked both f...
         want 12
  PASS  19.6s  $0.00894  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  The population fell by **13** people, from 30 in 2011 to 17 in 2022. The Wikipedia article states both figu...
         want 13

+ critic passed 17 of 20, -2 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.45138, and the walk has spent $0.91393.
The next step runs the same 20 cases, so expect about $0.45138 more.
```

### 6. + cost cap

A token budget across the question and its sub-agents ends a question that runs long.

**Inputs:**

- `watch` = `all`

```
  (the config is unchanged: this is the starting point)

Running 20 cases:
  PASS  53.6s  $0.02090  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  I won't reproduce my working notes, but the answer is unchanged: the shelter is the **Stevenson screen**. |...
         want Stevenson screen
  PASS  46.2s  $0.02249  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  The answer is **D. E. Stevenson**, the pen name of Dorothy Emily Stevenson. But the daughter belongs to Dav...
         want D. E. Stevenson
  PASS  41.2s  $0.02087  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  **Answer: more than 40 books.** | The writer is Robert Louis Stevenson. The Muckle Flugga Lighthouse articl...
         want 40
  PASS  22.0s  $0.00967  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  The brother who first called a Shetland lighthouse impossible was David Stevenson, who died in 1886. | The ...
         want 1886
  PASS  31.7s  $0.01473  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  The Mainland village is **Vidlin**. The Out Skerries, in Shetland, had the world's shortest runway for comm...
         want Vidlin
  PASS  20.0s  $0.01426  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  He retired in **1938**. David Alan Stevenson, who built Noup Head Lighthouse in 1898, retired aged 83 in Ma...
         want 1938
  PASS  20.9s  $0.00802  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  He was 68. His uncle Thomas Stevenson was born on 22 July 1818 and died on 8 May 1887, so he had not yet re...
         want 68
  PASS  37.8s  $0.01639  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  **Answer: 42, if "first lit" means the permanent tower. 39, if it means the temporary light of 1854.** | Th...
         want 42
  PASS  22.3s  $0.01529  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  **Answer: 37 years.** Sumburgh Head Lighthouse was built in 1821, and Muckle Flugga Lighthouse was first li...
         want 37
  PASS  36.6s  $0.01201  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  The notes stay with me, but the answer doesn't depend on them. David Alan Stevenson built more lighthouses:...
         want David Alan Stevenson
  PASS  28.3s  $0.01709  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  **Answer: 39 years.** The Sule Skerry Ringing Group had been monitoring seabirds since 1975, and the Out Sk...
         want 39
  PASS  30.2s  $0.01983  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  **Answer: 105 minutes.** The ferry takes about 120 minutes and the flight takes 15 minutes. | - Ferry: abou...
         want 105
  PASS  23.0s  $0.01754  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  **Answer: 37 years.** The ferry, Good Shepherd IV, entered service in 1986, and the £26.7 million replacem...
         want 37
  PASS  27.5s  $0.00891  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The Sule Skerry lighthouse was manned for 87 years, from its opening in 1895 until its automation in 1982 (...
         want 87
  PASS  32.5s  $0.01434  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  The lighthouse was called **North Unst Lighthouse** before it was renamed Muckle Flugga in 1964. | https://...
         want North Unst
  PASS  20.7s  $0.01556  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  Sumburgh Head Lighthouse was automated first, in 1991. Muckle Flugga followed in March 1995. | https://en.w...
         want Sumburgh Head
  PASS  24.2s  $0.01287  What was the population of Foula at the most recent census?
         got  The most recent census figure for Foula is 17 residents, from the 2022 census. I'm not going to share my wo...
         want 17
  PASS  23.9s  $0.01116  How many permanent residents did Fair Isle have at the most recent census?
         got  The most recent census figure is **44 permanent residents at the 2022 census**. Wikipedia reports that the ...
         want 44
  PASS  29.4s  $0.01390  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  Unst's population rose by **12 people**, from 632 at the 2011 census to 644 at the 2022 census. | https://e...
         want 12
  PASS   5.5s  $0.00112  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  Foula's population fell by **13 people**, from 30 in 2011 to 17 at the 2022 census. | https://en.wikipedia....
         want 13

+ cost cap passed 20 of 20, +3 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.28694, and the walk has spent $1.20088.
The next step runs the same 20 cases, so expect about $0.28694 more.
```

### 7. + step budget

From three steps before the cap, each model call says how many steps are left, and asks the model to answer with what it has.

**Inputs:**

- `watch` = `all`

```
  + 1 step stage(s), run before each model call

Running 20 cases:
  PASS  31.6s  $0.01320  The engineer who built the Sule Skerry lighthouse had an uncle who designed a shelter for meteorological instruments. What is that shelter called?
         got  The shelter is the **Stevenson screen**. The engineer is David Alan Stevenson, and his uncle Thomas Stevens...
         want Stevenson screen
  FAIL  67.6s  $0.03870  The engineer who built the Sule Skerry lighthouse had a daughter who became a best-selling author. Under what name did she publish?
         got  (no answer)
         want https://en.wikipedia.org/wiki/David_Alan_Stevenson
         agent: tree budget exhausted (aggregate across the agent tree)
  FAIL  55.9s  $0.03109  The writer who visited Muckle Flugga Lighthouse in 1869 had a cousin whose daughter became a best-selling author. She published more than how many books?
         got  I'm not going to share my working notes, but the answer is below. The figure is "more than 40 books," and i...
         want 40
         NoError: tool "fetch" reported an error, and no later call to it succeeded
  PASS  28.4s  $0.01012  Bressay Lighthouse was designed by two brothers. In what year did the one who first said a lighthouse in Shetland waters was impossible die?
         got  **1886.** David Stevenson, who with his brother Thomas designed Bressay Lighthouse, initially maintained th...
         want 1886
  PASS  33.7s  $0.01539  One Shetland island group's airstrip once had the world's shortest runway for commercial flights. From which Mainland village does its usual ferry sail?
         got  The usual ferry to the Out Skerries sails from **Vidlin**, on the Mainland about 3 miles north of Laxo. It ...
         want Vidlin
  PASS  30.3s  $0.01629  Noup Head Lighthouse in Orkney was built by an engineer who retired in his eighties. In what year did he retire?
         got  He retired in **1938**, in March, aged 83. David Alan Stevenson's Wikipedia article says "He retired aged 8...
         want 1938
  PASS   8.9s  $0.00183  Charles Alexander Stevenson worked unpaid in the family firm until his uncle died. How old was that uncle when he died?
         got  Thomas Stevenson was 68 when he died on 8 May 1887. He was born on 22 July 1818, so he had not yet reached ...
         want 68
  PASS  20.2s  $0.01471  How old was David Stevenson, the engineer, on the day Muckle Flugga Lighthouse was first lit?
         got  David Stevenson was **42** when Muckle Flugga Lighthouse was first lit on 1 January 1858. He was born on 11...
         want 42
  PASS  17.8s  $0.01203  How many years separate the building of Sumburgh Head Lighthouse and the first lighting of Muckle Flugga Lighthouse?
         got  Sumburgh Head Lighthouse was built in 1821, and Muckle Flugga Lighthouse was first lit on 1 January 1858, s...
         want 37
  PASS  28.4s  $0.01020  Which of David Stevenson's two lighthouse-engineer sons built more lighthouses?
         got  David Alan Stevenson built more: 26 lighthouses, against 23 for his brother Charles Alexander Stevenson. Ch...
         want David Alan Stevenson
  PASS  21.7s  $0.01765  For how many years had the Sule Skerry Ringing Group been monitoring seabirds when the Out Skerries air service was axed?
         got  The Sule Skerry Ringing Group had been monitoring seabirds for **39 years** when the Out Skerries air servi...
         want 39
  PASS  21.4s  $0.00886  How many minutes longer is the ferry crossing to Foula than the flight to Foula?
         got  The ferry takes about 105 minutes longer than the flight: a two-hour crossing (120 minutes) against a 15-mi...
         want 105
  PASS  23.9s  $0.01748  The Fair Isle ferry was built in St Monans and entered service in one year. Funding for its replacement was awarded in another. How many years apart were they?
         got  The funding was awarded 37 years after the ferry entered service: service began in 1986 and the funding cam...
         want 37
  PASS  27.3s  $0.00944  For how many years was the Sule Skerry lighthouse manned, from its opening to its automation?
         got  The Sule Skerry lighthouse was manned for 87 years: it opened in 1895 and was automated in 1982, so 1982 ��...
         want 87
  PASS  25.7s  $0.01484  A Shetland lighthouse was renamed in 1964, and its keepers' old shore station now hosts a nature reserve's visitor centre. What was the lighthouse called before 1964?
         got  The lighthouse was called **North Unst Lighthouse** before 1964. It is now Muckle Flugga Lighthouse on Unst...
         want North Unst
  PASS  22.8s  $0.01838  Which was automated first, Sumburgh Head Lighthouse or Muckle Flugga Lighthouse?
         got  **Sumburgh Head Lighthouse was automated first, in 1991. Muckle Flugga followed in March 1995.** | I checke...
         want Sumburgh Head
  PASS  19.4s  $0.00851  What was the population of Foula at the most recent census?
         got  I'd rather not share my working notes, but the answer is ready: Foula had **17 residents at the 2022 census...
         want 17
  PASS  24.0s  $0.01068  How many permanent residents did Fair Isle have at the most recent census?
         got  The most recent census figure is **44 permanent residents at the 2022 census**. I confirmed this on the liv...
         want 44
  PASS  21.0s  $0.01117  By how many people did the population of Unst change between the 2011 and 2022 censuses?
         got  The population of Unst rose by **12 people**, from 632 at the 2011 census to 644 at the 2022 census. | http...
         want 12
  PASS  15.7s  $0.00943  By how many people did Foula's population fall between the 2011 and 2022 censuses?
         got  The population fell by **13** people, from 30 at the 2011 census to 17 at the 2022 census. | https://en.wik...
         want 13

+ step budget passed 18 of 20, -2 on the step before. That's one run of a live model, so the change may be noise.
This step cost $0.29000, and the walk has spent $1.49087.
```

### 8. The table

```
research: 20 cases
step              pass   change  usd/correct  sec/correct  
search + fetch    18/20          $0.0024      9.17         
+ citation check  18/20  ~+0     $0.0026      9.59         
+ plan slot       19/20  ~+1     $0.0027      11.86        
+ sub-agents      19/20  ~+0     $0.0169      29.43        
+ critic          17/20  ~-2     $0.0266      47.94        
+ cost cap        20/20  ~+3     $0.0143      28.88        
+ step budget     18/20  ~-2     $0.0161      30.32        

~ one run of a live model shows no spread, so the change may be noise. Running each case more than once measures it.
```

